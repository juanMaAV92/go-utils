package postgres

import (
	"context"

	"github.com/juanMaAV92/go-utils/pagination"
)

// Paginate returns the page of f, as Many does, and how many rows there are in all. It
// takes base and its args as Filter.Build does.
func Paginate[T any](ctx context.Context, db *DB, f *Filter, base string, args ...any) (pagination.Page[T], error) {
	var none pagination.Page[T]
	if f.page == nil {
		return none, plainError("Paginate needs a filter with Page")
	}
	sql, all, err := f.Build(base, args...)
	if err != nil {
		return none, err
	}
	rows, err := Many[T](ctx, db, sql, all...)
	if err != nil {
		return none, err
	}
	offset := f.page.Offset()
	total := int64(offset + len(rows))
	if len(rows) == f.page.Limit || len(rows) == 0 && offset > 0 { // otherwise it is the last page
		b, err := f.where(base, args)
		if err != nil {
			return none, err
		}
		if total, err = Count(ctx, db, "SELECT count(*) FROM (\n"+b.String()+"\n) AS counted", b.args...); err != nil {
			return none, err
		}
	}
	return pagination.NewPage(rows, total, *f.page), nil
}

// GroupBy indexes rows by a key. It puts together a relation read in a second query:
//
//	pets, err := postgres.Many[Pet](ctx, db, `SELECT ... WHERE owner_id = ANY($1)`, ownerIDs)
//	byOwner := postgres.GroupBy(pets, func(p Pet) int64 { return p.OwnerID })
func GroupBy[K comparable, V any](rows []V, key func(V) K) map[K][]V {
	out := make(map[K][]V)
	for _, row := range rows {
		k := key(row)
		out[k] = append(out[k], row)
	}
	return out
}
