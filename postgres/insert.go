package postgres

import (
	"context"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
)

// plainError is an error whose text is ours, and so is safe to show.
type plainError string

func (e plainError) Error() string { return "postgres: " + string(e) }

const errSkipped = plainError("a trigger skipped a row that was being inserted")

// Insert adds a row and then fills it with what the database stored, such as a
// generated id. If it fails, row does not change. The row is stored even so in one case,
// which the error tells: when what the database returned does not fit in T, such as a
// NULL in a field that is not a pointer.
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
			return &hiddenError{text: "postgres: the row was inserted, but " + describe(err), cause: err}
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

const (
	maxBatch      = 1000
	maxParameters = 65535 // of one statement, in the protocol of Postgres
)

func batchSize(columns int) int { return max(1, min(maxBatch, maxParameters/max(columns, 1))) }

// InsertMany adds all the rows or none, and then fills them as Insert does. If it fails,
// rows does not change. For very large loads that do not need the stored values,
// CopyFrom is faster.
func (t *Table[T]) InsertMany(ctx context.Context, db *DB, rows []T) error {
	if len(rows) == 0 {
		return nil
	}
	stored := slices.Clone(rows)
	columns, _ := t.written(stored)
	err := db.Tx(ctx, func(ctx context.Context) error {
		for batch := range slices.Chunk(stored, batchSize(len(columns))) {
			if err := t.insertBatch(ctx, db, columns, batch); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		copy(rows, stored)
	}
	return err
}

// written returns the columns with a value in some row, and which of them take their
// DEFAULT in others.
func (t *Table[T]) written(rows []T) (columns []*column, mixed []*column) {
	for i := range t.columns {
		c := &t.columns[i]
		omitted := 0
		if c.readOnly {
			continue
		}
		if c.omitZero {
			for j := range rows {
				if c.omits(reflect.ValueOf(&rows[j]).Elem().FieldByIndex(c.index)) {
					omitted++
				}
			}
		}
		if omitted < len(rows) {
			columns = append(columns, c)
			if omitted > 0 {
				mixed = append(mixed, c)
			}
		}
	}
	return columns, mixed
}

func (t *Table[T]) insertBatch(ctx context.Context, db *DB, columns []*column, rows []T) error {
	if len(columns) == 0 { // all of them take their DEFAULT, which needs one to name
		columns = []*column{&t.columns[0]}
	}
	// Not prepared: each size and mix of DEFAULT is another statement, and all of them
	// would stay in the memory of the connection.
	args := []any{pgx.QueryExecModeDescribeExec}
	var sql strings.Builder
	sql.WriteString("INSERT INTO " + t.quoted + " (")
	for i, c := range columns {
		if i > 0 {
			sql.WriteString(", ")
		}
		sql.WriteString(c.quoted)
	}
	sql.WriteString(") VALUES ")
	for i := range rows {
		v := reflect.ValueOf(&rows[i]).Elem()
		if i > 0 {
			sql.WriteString(", ")
		}
		for j, c := range columns {
			sql.WriteByte("(,"[min(j, 1)])
			if field := v.FieldByIndex(c.index); c.omits(field) {
				sql.WriteString("DEFAULT")
			} else {
				sql.WriteString("$" + strconv.Itoa(len(args)))
				args = append(args, field.Interface())
			}
		}
		sql.WriteByte(')')
	}
	sql.WriteString(t.returning)
	return db.run(ctx, sql.String(), func(q querier) error {
		stored, err := q.Query(ctx, sql.String(), args...)
		if err != nil {
			return err
		}
		defer stored.Close()
		n := 0
		for ; stored.Next(); n++ {
			if err := t.scan(stored, &rows[n]); err != nil {
				return err
			}
		}
		if err := stored.Err(); err != nil {
			return err
		}
		if n != len(rows) {
			return errSkipped // and there is no telling which one
		}
		return nil
	})
}

// CopyFrom loads all the rows or none with COPY, the fastest way, and returns how many.
// It does not fill them. As COPY cannot mix values and defaults, an omitzero field must
// be zero in all the rows or in none.
func (t *Table[T]) CopyFrom(ctx context.Context, db *DB, rows []T) (int64, error) {
	if len(rows) == 0 {
		return 0, nil
	}
	columns, mixed := t.written(rows)
	if len(mixed) > 0 {
		return 0, plainError("COPY: the column " + mixed[0].name + " is zero only in some rows")
	}
	if len(columns) == 0 {
		return 0, plainError("COPY: the rows have no values")
	}
	names := make([]string, len(columns))
	for i, c := range columns {
		names[i] = c.name
	}
	source := pgx.CopyFromSlice(len(rows), func(i int) ([]any, error) {
		v := reflect.ValueOf(&rows[i]).Elem()
		values := make([]any, len(columns))
		for j, c := range columns {
			values[j] = v.FieldByIndex(c.index).Interface()
		}
		return values, nil
	})
	var n int64
	err := db.run(ctx, "COPY "+t.quoted, func(q querier) (err error) {
		n, err = q.CopyFrom(ctx, t.name, names, source)
		return err
	})
	return n, err
}
