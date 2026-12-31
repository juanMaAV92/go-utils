package postgres

import (
	"context"
	"reflect"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
)

// plainError is an error whose text is ours, and so is safe to show.
type plainError string

func (e plainError) Error() string { return "postgres: " + string(e) }

const errSkipped = plainError("a trigger skipped a row that was being inserted")

// Insert adds a row and then fills it with what the database stored, such as a
// generated id. If it fails, row does not change.
func (t *Table[T]) Insert(ctx context.Context, db *DB, row *T) error {
	v := reflect.ValueOf(row).Elem()
	omitted := make([]byte, len(t.columns))
	args := make([]any, 0, len(t.columns))
	for i := range t.columns {
		c := &t.columns[i]
		omitted[i] = '0'
		if field := v.FieldByIndex(c.index); c.omits(field) {
			omitted[i] = '1'
		} else {
			args = append(args, field.Interface())
		}
	}
	sql := t.insertSQL(string(omitted))
	return db.run(ctx, sql, func(q querier) error {
		rows, err := q.Query(ctx, sql, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		stored := *row
		if !rows.Next() {
			if rows.Err() != nil {
				return rows.Err()
			}
			return errSkipped
		}
		if err := t.scan(rows, &stored); err != nil {
			return err
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		*row = stored
		return nil
	})
}

func (t *Table[T]) insertSQL(omitted string) string {
	if sql, ok := t.inserts.Load(omitted); ok {
		return sql.(string)
	}
	var names, values []string
	for i, c := range t.columns {
		if omitted[i] == '0' {
			names = append(names, c.quoted)
			values = append(values, "$"+strconv.Itoa(len(names)))
		}
	}
	sql := "INSERT INTO " + t.quoted + " (" + strings.Join(names, ", ") + ") VALUES (" + strings.Join(values, ", ") + ")" + t.returning
	if len(names) == 0 {
		sql = "INSERT INTO " + t.quoted + " DEFAULT VALUES" + t.returning
	}
	t.inserts.Store(omitted, sql)
	return sql
}

// scan reads the columns of returning into row. They start from zero, so that nothing
// is written through a pointer or a map that row shares with the caller.
func (t *Table[T]) scan(rows pgx.Rows, row *T) error {
	v := reflect.ValueOf(row).Elem()
	targets := make([]any, len(t.columns))
	for i := range t.columns {
		field := v.FieldByIndex(t.columns[i].index)
		field.SetZero()
		targets[i] = field.Addr().Interface()
	}
	return rows.Scan(targets...)
}
