package postgres

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
)

// ErrNoTx means that a function that needs a transaction got a context without one.
var ErrNoTx = errors.New("postgres: the context has no transaction")

// currentTx returns the innermost transaction of ctx.
func currentTx(ctx context.Context) (*txState, error) {
	s, ok := ctx.Value(currentKey{}).(*txState)
	switch {
	case !ok:
		return nil, ErrNoTx
	case s.ended.Load():
		return nil, ErrTxEnded
	}
	return s, nil
}

// AfterCommit runs fn once the transaction of ctx is committed, such as to clear a
// cache or publish an event. If it is rolled back, fn never runs. Inside a nested
// transaction it waits for the outermost one of the same DB.
//
// The functions run in order before Tx returns, when its connection is already free.
// Their context is the one given to Tx, but it is never cancelled. A panic is logged and
// does not reach the others nor the caller. They are not kept anywhere: if the process
// dies after the commit, they are lost.
func AfterCommit(ctx context.Context, fn func(ctx context.Context)) error {
	s, err := currentTx(ctx)
	if err != nil {
		return err
	}
	s.afterCommit = append(s.afterCommit, fn)
	return nil
}

func (db *DB) runAfterCommit(ctx context.Context, fns []func(ctx context.Context)) {
	ctx = context.WithoutCancel(ctx)
	for _, fn := range fns {
		func() {
			defer func() {
				if v := recover(); v != nil {
					db.logPanic(ctx, v)
				}
			}()
			fn(ctx)
		}()
	}
}

func (db *DB) logPanic(ctx context.Context, v any) {
	args := []any{"error", fmt.Sprint(v), "stack", string(debug.Stack())}
	if db.log == nil {
		slog.Default().ErrorContext(ctx, "a function of AfterCommit panicked", args...)
		return
	}
	db.log.Error(ctx, "postgres.after_commit", "a function of AfterCommit panicked", args...)
}
