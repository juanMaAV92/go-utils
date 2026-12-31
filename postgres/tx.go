package postgres

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/juanMaAV92/go-utils/retry"
)

// ErrTxEnded means that a context was used after its transaction ended.
var ErrTxEnded = errors.New("postgres: the transaction of this context has already ended")

// endTimeout limits COMMIT and ROLLBACK, which do not stop when the caller leaves: a
// COMMIT cut in half would leave its result unknown.
const endTimeout = 5 * time.Second

type txOptions struct {
	pgx.TxOptions
	attempts int
}

// TxOption configures Tx.
type TxOption func(*txOptions)

// Isolation sets the isolation level. The default is the one of the database, normally
// pgx.ReadCommitted.
func Isolation(level pgx.TxIsoLevel) TxOption {
	return func(o *txOptions) { o.IsoLevel = level }
}

// ReadOnly makes Postgres reject any change.
func ReadOnly() TxOption {
	return func(o *txOptions) { o.AccessMode = pgx.ReadOnly }
}

// RetryConflicts runs the whole function again, up to that many attempts in all, if
// Postgres cancels it because of another transaction: a serialization failure or a
// deadlock. Whatever fn does outside the database happens again too.
//
// It waits a little longer before each attempt, from 10 ms up to 1 s. The conflict lasts
// until the COMMIT of the other transaction is on disk, so 5 attempts, which wait some
// 150 ms at most, may not be enough if the disk is slow.
func RetryConflicts(attempts int) TxOption {
	return func(o *txOptions) { o.attempts = attempts }
}

// txState is a transaction, or a savepoint inside one.
type txState struct {
	db      *DB
	tx      pgx.Tx
	ended   atomic.Bool
	failure error // why Postgres rejects its queries, if it does

	afterCommit []func(ctx context.Context)
}

// A context has the transaction of each DB, and apart the innermost of them all.
type (
	txKey      struct{ db *DB }
	currentKey struct{}
)

// InTx tells whether ctx belongs to a transaction that is still open.
func InTx(ctx context.Context) bool {
	s, ok := ctx.Value(currentKey{}).(*txState)
	return ok && !s.ended.Load()
}

// Tx runs fn in a transaction. Everything that receives the ctx of fn takes part in it,
// so that a service can group the work of several repositories. It is committed if fn
// returns nil, and rolled back on an error, a panic or if ctx is cancelled.
//
// Inside another transaction of the same DB it is a savepoint: if it fails, only its
// own changes are undone, and the outer one decides about the rest. It takes no options
// there.
//
// If Postgres reports an error, such as a duplicate, it rejects the queries that follow.
// Tx returns that error even if fn does not. To go on after an expected failure, put it
// in a nested Tx. An error that does not come from Postgres, such as ErrNotFound or a
// NULL that does not fit in its field, spoils nothing: whether to go on is up to fn.
//
// Do not use the ctx of fn from several goroutines at once.
func (db *DB) Tx(ctx context.Context, fn func(ctx context.Context) error, opts ...TxOption) error {
	outer, nested := ctx.Value(txKey{db}).(*txState)
	if nested {
		if len(opts) > 0 {
			return errors.New("postgres: a nested transaction takes no options")
		}
		return db.nestedTx(ctx, outer, fn)
	}
	o := txOptions{attempts: 1}
	for _, opt := range opts {
		opt(&o)
	}
	var state *txState
	policy := retry.Policy{
		Attempts: max(o.attempts, 1), BaseDelay: 10 * time.Millisecond, MaxDelay: time.Second,
		Retryable: func(err error) bool { return isConflict(err) || isConflict(state.failure) },
	}
	_, err := retry.Do(ctx, policy, func(ctx context.Context) (struct{}, error) {
		state = &txState{db: db}
		return struct{}{}, db.topTx(ctx, state, o.TxOptions, fn)
	})
	if err == nil {
		db.runAfterCommit(ctx, state.afterCommit)
	}
	return err
}

func isConflict(err error) bool {
	pgErr, ok := errors.AsType[*Error](err)
	return ok && (pgErr.Code == "40001" || pgErr.Code == "40P01")
}

func (db *DB) topTx(ctx context.Context, s *txState, opts pgx.TxOptions, fn func(ctx context.Context) error) error {
	conn, err := db.acquire(ctx)
	if err == nil {
		defer conn.Release()
		s.tx, err = conn.BeginTx(ctx, opts)
	}
	if err != nil {
		return db.failed(ctx, "BEGIN", err)
	}
	return s.run(ctx, fn)
}

func (db *DB) nestedTx(ctx context.Context, outer *txState, fn func(ctx context.Context) error) error {
	if outer.ended.Load() {
		return db.failed(ctx, "SAVEPOINT", ErrTxEnded)
	}
	tx, err := outer.tx.Begin(ctx)
	if err != nil {
		return outer.failed(ctx, "SAVEPOINT", err)
	}
	s := &txState{db: db, tx: tx}
	if err := s.run(ctx, fn); err != nil {
		return err
	}
	outer.afterCommit = append(outer.afterCommit, s.afterCommit...)
	return nil
}

// run calls fn and ends the transaction, whichever way fn ends.
func (s *txState) run(ctx context.Context, fn func(ctx context.Context) error) error {
	commit := false
	defer func() {
		s.ended.Store(true)
		if !commit { // also after a panic or a runtime.Goexit
			end, cancel := context.WithTimeout(context.WithoutCancel(ctx), endTimeout)
			defer cancel()
			_ = s.tx.Rollback(end) // if it fails the connection is closed, which also undoes it
		}
	}()
	inside := context.WithValue(ctx, txKey{s.db}, s)
	if err := fn(context.WithValue(inside, currentKey{}, s)); err != nil {
		return err
	}
	if ctx.Err() != nil {
		return translate(ctx, "", ctx.Err())
	}
	if s.tx.Conn().PgConn().TxStatus() == 'E' {
		return s.ignored()
	}
	commit = true
	s.ended.Store(true)
	end, cancel := context.WithTimeout(context.WithoutCancel(ctx), endTimeout)
	defer cancel()
	err := s.tx.Commit(end)
	if errors.Is(err, pgx.ErrTxCommitRollback) {
		return s.ignored()
	}
	if err != nil {
		return s.db.failed(end, "COMMIT", err)
	}
	return nil
}

func (s *txState) ignored() error {
	const text = "postgres: the transaction was undone because the error of a query was ignored"
	if s.failure == nil {
		return errors.New(text)
	}
	return fmt.Errorf("%s: %w", text, s.failure)
}

// failed is DB.failed, and remembers the error if it spoiled the transaction, for
// ignored and for RetryConflicts.
func (s *txState) failed(ctx context.Context, sql string, err error) error {
	err = s.db.failed(ctx, sql, err)
	pgErr, answered := errors.AsType[*Error](err)
	if answered && pgErr.Code != "25P02" { // which only says that an earlier one failed
		s.failure = err
	}
	return err
}
