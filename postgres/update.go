package postgres

import (
	"context"
	"maps"
	"slices"
	"strings"
)

// Set has the new values by column. A zero value or a nil is stored as it is.
type Set map[string]any

// Update changes the rows that match and returns how many. It also sets the autoupdate
// columns to now(), unless set has them, and leaves out the rows that SoftDelete marked.
// It fails without a condition, without values, or with a column that is not in T.
func (t *Table[T]) Update(ctx context.Context, db *DB, set Set, where Cond) (int64, error) {
	if len(set) == 0 {
		return 0, plainError("Update has nothing to set")
	}
	var b builder
	b.WriteString("UPDATE " + t.quoted + " SET ")
	// In order, so that the same change is always the same prepared statement.
	for i, name := range slices.Sorted(maps.Keys(set)) {
		c := t.byName[name]
		if c == nil {
			return 0, plainError("the table " + t.quoted + " has no column " + name)
		}
		if c.readOnly {
			return 0, plainError("the column " + name + " is readonly")
		}
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(c.quoted + " = ")
		value, ok := set[name].(expr)
		if !ok {
			value = expr{fragment{"?", []any{set[name]}}}
		}
		if err := b.add(value.fragment); err != nil {
			return 0, err
		}
	}
	for _, c := range t.columns {
		if _, given := set[c.name]; c.autoUpdate && !given {
			b.WriteString(", " + c.quoted + " = now()")
		}
	}
	return t.change(ctx, db, &b, where, true)
}

// Delete removes the rows that match for good, also those that SoftDelete marked, and
// returns how many.
func (t *Table[T]) Delete(ctx context.Context, db *DB, where Cond) (int64, error) {
	var b builder
	b.WriteString("DELETE FROM " + t.quoted)
	return t.change(ctx, db, &b, where, false)
}

// SoftDelete marks the rows that match as deleted, and returns how many were not yet.
// Reading them is up to each query: add deleted_at IS NULL.
func (t *Table[T]) SoftDelete(ctx context.Context, db *DB, where Cond) (int64, error) {
	if t.softDelete == nil {
		return 0, plainError("the table " + t.quoted + " has no softdelete column")
	}
	var b builder
	b.WriteString("UPDATE " + t.quoted + " SET " + t.softDelete.quoted + " = now()")
	return t.change(ctx, db, &b, where, true)
}

func (t *Table[T]) change(ctx context.Context, db *DB, b *builder, where Cond, onlyAlive bool) (int64, error) {
	if strings.TrimSpace(where.sql) == "" {
		return 0, ErrNoCondition
	}
	b.WriteString(" WHERE ")
	if err := b.condition(where.fragment); err != nil {
		return 0, err
	}
	if onlyAlive && t.softDelete != nil {
		b.WriteString(" AND " + t.softDelete.quoted + " IS NULL")
	}
	return Exec(ctx, db, b.String(), b.args...)
}
