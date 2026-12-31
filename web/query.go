package web

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/juanMaAV92/go-utils/errors"
	"github.com/juanMaAV92/go-utils/timeutil"
)

// QueryReader reads the query of a URL with types. A blank parameter counts as
// absent. Problems are kept for Err, so the client gets all of them at once:
//
//	q := web.Query(r)
//	active, from := q.Bool("active"), q.Date("from")
//	if err := q.Err(); err != nil {
//		return err
//	}
type QueryReader struct {
	values   url.Values
	problems []string
}

// Query reads the query of r.
func Query(r *http.Request) *QueryReader { return &QueryReader{values: r.URL.Query()} }

// Required notes a problem for each absent parameter.
func (q *QueryReader) Required(names ...string) {
	for _, name := range names {
		if len(q.List(name)) == 0 {
			q.problem(name, "is required")
		}
	}
}

// String returns def if the parameter is absent.
func (q *QueryReader) String(name, def string) string {
	if v := q.get(name); v != "" {
		return v
	}
	return def
}

// Int returns def if the parameter is absent.
func (q *QueryReader) Int(name string, def int) int {
	v := q.get(name)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		q.problem(name, "must be an integer")
		return def
	}
	return n
}

// Bool accepts true, false, 1 and 0. It returns nil if the parameter is absent.
func (q *QueryReader) Bool(name string) *bool {
	switch q.get(name) {
	case "":
		return nil
	case "true", "1":
		return new(true)
	case "false", "0":
		return new(false)
	}
	q.problem(name, "must be true or false")
	return nil
}

// UUID returns nil if the parameter is absent.
func (q *QueryReader) UUID(name string) *uuid.UUID {
	v := q.get(name)
	if v == "" {
		return nil
	}
	id, err := parseUUID(v)
	if err != nil {
		q.problem(name, "must be a valid UUID")
		return nil
	}
	return &id
}

// Date reads YYYY-MM-DD. It returns nil if the parameter is absent.
func (q *QueryReader) Date(name string) *timeutil.Date {
	v := q.get(name)
	if v == "" {
		return nil
	}
	d, err := timeutil.ParseDateOnly(v)
	if err != nil {
		q.problem(name, "must be a date with the format YYYY-MM-DD")
		return nil
	}
	return &d
}

// Enum accepts only the allowed values. It returns def if the parameter is absent.
func (q *QueryReader) Enum(name, def string, allowed ...string) string {
	v := q.get(name)
	switch {
	case v == "":
		return def
	case slices.Contains(allowed, v):
		return v
	}
	q.problem(name, "must be one of: "+strings.Join(allowed, ", "))
	return def
}

// List reads ?a=1&a=2 and ?a=1,2, without blanks.
func (q *QueryReader) List(name string) []string {
	var out []string
	for _, v := range q.values[name] {
		for item := range strings.SplitSeq(v, ",") {
			if item = strings.TrimSpace(item); item != "" {
				out = append(out, item)
			}
		}
	}
	return out
}

// UUIDs reads a list of at most max different ids, in order.
func (q *QueryReader) UUIDs(name string, max int) []uuid.UUID {
	var out []uuid.UUID
	seen := map[uuid.UUID]bool{}
	for _, item := range q.List(name) {
		id, err := parseUUID(item)
		if err != nil {
			q.problem(name, "must contain only valid UUIDs")
			return nil
		}
		if seen[id] {
			continue
		}
		if len(out) == max {
			q.problem(name, fmt.Sprintf("must have at most %d values", max))
			return nil
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

// Err returns every problem found so far in one 400, or nil.
func (q *QueryReader) Err() error {
	if len(q.problems) == 0 {
		return nil
	}
	return errors.New(http.StatusBadRequest, errors.ValidationErrorCode, q.problems)
}

func (q *QueryReader) get(name string) string { return strings.TrimSpace(q.values.Get(name)) }

func (q *QueryReader) problem(name, text string) {
	q.problems = append(q.problems, name+" "+text)
}

// PathUUID reads a path parameter, such as {id}.
func PathUUID(r *http.Request, name string) (uuid.UUID, error) {
	id, err := parseUUID(r.PathValue(name))
	if err != nil {
		return uuid.UUID{}, errors.New(http.StatusBadRequest, errors.ValidationErrorCode, []string{name + " must be a valid UUID"})
	}
	return id, nil
}

// parseUUID accepts only the usual form: uuid.Parse also takes braces and urn:.
func parseUUID(s string) (uuid.UUID, error) {
	if len(s) != 36 {
		return uuid.UUID{}, fmt.Errorf("web: a UUID has 36 characters")
	}
	return uuid.Parse(s)
}
