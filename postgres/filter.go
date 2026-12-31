package postgres

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	apierrors "github.com/juanMaAV92/go-utils/errors"
	"github.com/juanMaAV92/go-utils/pagination"
)

// Filter puts together the optional parts of a query: conditions, order and page.
//
//	f := postgres.NewFilter().
//		And("business_id = ?", id).
//		AndIf(q != "", "name ILIKE ?", postgres.Contains(q)).
//		Sort(sort, map[string]string{"name": "name", "date": "created_at"}).
//		OrderBy("id").
//		Page(params)
//	page, err := postgres.Paginate[Client](ctx, db, f, `SELECT id, name FROM clients`)
type Filter struct {
	conditions []fragment
	order      []string
	page       *pagination.Params
	limit      *int
	err        error
}

// NewFilter returns a Filter that changes nothing.
func NewFilter() *Filter { return &Filter{} }

// And adds a condition, with ? for its arguments as in Where. All of them must be met.
func (f *Filter) And(sql string, args ...any) *Filter {
	f.conditions = append(f.conditions, fragment{sql, args})
	return f
}

// AndIf adds a condition only if ok.
func (f *Filter) AndIf(ok bool, sql string, args ...any) *Filter {
	if !ok {
		return f
	}
	return f.And(sql, args...)
}

// Sort orders by what the caller of the service asks for: a name of allowed, with a -
// before it for descending. allowed gives the column, or a single expression, for each
// name. An empty value does nothing, and any other is a 400 that lists the names. The
// text of value never reaches the SQL.
func (f *Filter) Sort(value string, allowed map[string]string) *Filter {
	if value == "" {
		return f
	}
	name, descending := strings.CutPrefix(value, "-")
	column, ok := allowed[name]
	if !ok {
		names := strings.Join(slices.Sorted(maps.Keys(allowed)), ", ")
		f.err = apierrors.ErrBadRequest("sort must be one of: " + names + "; with - before it for descending")
		return f
	}
	if descending {
		column += " DESC"
	}
	f.order = append(f.order, column)
	return f
}

// OrderBy adds an order written in the program, after the ones already there. End with
// a unique column: otherwise rows can repeat or go missing between pages.
func (f *Filter) OrderBy(sql string) *Filter {
	f.order = append(f.order, sql)
	return f
}

// Limit sets the most rows to return.
func (f *Filter) Limit(n int) *Filter {
	f.limit, f.page = &n, nil
	return f
}

// Page asks for one page. It replaces Limit.
func (f *Filter) Page(p pagination.Params) *Filter {
	p.Limit = pagination.NewPage[any](nil, 0, p).Meta.Limit // with the default of the package
	f.page, f.limit = &p, nil
	return f
}

// Build returns base with the WHERE, ORDER BY and LIMIT of the filter, and all the
// arguments. args are those of base, which uses $1 as in One and Many.
//
// base ends in its FROM and its joins. If it needs a WHERE, a GROUP BY or an ORDER BY
// of its own, put it in a subquery: SELECT * FROM (...) AS t.
func (f *Filter) Build(base string, args ...any) (string, []any, error) {
	b, err := f.where(base, args)
	if err != nil {
		return "", nil, err
	}
	if len(f.order) > 0 {
		b.WriteString("\nORDER BY " + strings.Join(f.order, ", "))
	}
	var limit fragment
	switch {
	case f.page != nil:
		limit = fragment{"\nLIMIT ? OFFSET ?", []any{f.page.Limit, f.page.Offset()}}
	case f.limit != nil && *f.limit < 0:
		return "", nil, plainError(fmt.Sprintf("the limit %d is negative", *f.limit))
	case f.limit != nil:
		limit = fragment{"\nLIMIT ?", []any{*f.limit}}
	}
	if err := b.add(limit); err != nil {
		return "", nil, err
	}
	return b.String(), b.args, nil
}

func (f *Filter) where(base string, args []any) (*builder, error) {
	if f.err != nil {
		return nil, f.err
	}
	b := &builder{args: slices.Clone(args)}
	b.WriteString(base)
	for i, c := range f.conditions {
		if i == 0 {
			b.WriteString("\nWHERE ")
		} else {
			b.WriteString(" AND ")
		}
		if err := b.condition(c); err != nil {
			return nil, err
		}
	}
	return b, nil
}

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

// Contains is the argument of a LIKE or an ILIKE that looks for s anywhere, taking its
// % and _ literally.
func Contains(s string) string { return "%" + likeEscaper.Replace(s) + "%" }
