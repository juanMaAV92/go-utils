package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"sync"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// querier is what a connection and a transaction have in common.
type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	CopyFrom(ctx context.Context, table pgx.Identifier, columns []string, rows pgx.CopyFromSource) (int64, error)
}

// One returns the only row of a query. It returns ErrNotFound if there is none and
// ErrTooManyRows if there is more than one; add LIMIT 1 if any will do.
//
// T is a struct with a `db` tag for each column, or a single value such as int64,
// string, time.Time or uuid.UUID. Columns and fields must match exactly. Use a pointer
// for a value that can be NULL.
func One[T any](ctx context.Context, db *DB, sql string, args ...any) (T, error) {
	return collect(ctx, db, sql, args, pgx.CollectExactlyOneRow[T])
}

// Many returns all the rows of a query, as One does. Without rows it returns an empty
// slice, which is [] in JSON.
func Many[T any](ctx context.Context, db *DB, sql string, args ...any) ([]T, error) {
	return collect(ctx, db, sql, args, pgx.CollectRows[T])
}

// Count runs a SELECT count(*), with whatever joins it needs.
func Count(ctx context.Context, db *DB, sql string, args ...any) (int64, error) {
	return One[int64](ctx, db, sql, args...)
}

// Exec runs a statement and returns how many rows it changed.
func Exec(ctx context.Context, db *DB, sql string, args ...any) (int64, error) {
	var n int64
	err := db.run(ctx, sql, func(q querier) error {
		tag, err := q.Exec(ctx, sql, args...)
		n = tag.RowsAffected()
		return err
	})
	return n, err
}

func collect[T, R any](ctx context.Context, db *DB, sql string, args []any, read func(pgx.Rows, pgx.RowToFunc[T]) (R, error)) (R, error) {
	var out, zero R
	toRow, err := rowReader[T]()
	if err != nil {
		return zero, err
	}
	err = db.run(ctx, sql, func(q querier) error {
		rows, err := q.Query(ctx, sql, args...)
		if err != nil {
			return err
		}
		out, err = read(rows, toRow)
		return err
	})
	if err != nil {
		return zero, err
	}
	return out, nil
}

// run is the only way to the database: it takes the transaction of ctx or a free
// connection, and translates and logs the error.
func (db *DB) run(ctx context.Context, sql string, fn func(querier) error) error {
	if s, ok := ctx.Value(txKey{db}).(*txState); ok {
		if s.ended.Load() {
			return db.failed(ctx, sql, ErrTxEnded)
		}
		if err := fn(s.tx); err != nil {
			return s.failed(ctx, sql, err)
		}
		return nil
	}
	conn, err := db.acquire(ctx)
	if err == nil {
		err = func() error {
			defer conn.Release()
			return fn(conn)
		}()
	}
	if err != nil {
		return db.failed(ctx, sql, err)
	}
	return nil
}

// failed translates and logs an error.
func (db *DB) failed(ctx context.Context, sql string, err error) error {
	err = translate(ctx, sql, err)
	db.logFailure(ctx, sql, err)
	return err
}

type rowKind int

const (
	singleValue rowKind = iota
	structRow
	pointerToStruct
)

var rowKinds sync.Map // reflect.Type → rowKind

func rowReader[T any]() (pgx.RowToFunc[T], error) {
	t := reflect.TypeFor[T]()
	kind, ok := rowKinds.Load(t)
	if !ok {
		kind, _ = rowKinds.LoadOrStore(t, kindOf(t))
	}
	switch kind {
	case structRow:
		return pgx.RowToStructByName[T], nil
	case pointerToStruct:
		return nil, fmt.Errorf("postgres: read into %s, not into a pointer to it", t.Elem())
	}
	return pgx.RowTo[T], nil
}

func kindOf(t reflect.Type) rowKind {
	switch {
	case t.Kind() == reflect.Pointer && kindOf(t.Elem()) == structRow:
		return pointerToStruct
	case t.Kind() != reflect.Struct || reflect.PointerTo(t).Implements(reflect.TypeFor[sql.Scanner]()):
		return singleValue
	}
	for f := range t.Fields() {
		if f.IsExported() || f.Anonymous {
			return structRow
		}
	}
	return singleValue // such as time.Time or netip.Addr
}
