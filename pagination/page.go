// Package pagination reads page and cursor parameters from a query string and
// builds the matching responses.
package pagination

import (
	"cmp"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"

	"github.com/juanMaAV92/go-utils/errors"
)

const (
	defaultLimit = 20
	maxLimit     = 200
)

// Params is a page, counted from 1, and its size.
type Params struct{ Page, Limit int }

// Offset is how many rows come before the page.
func (p Params) Offset() int {
	p = p.normalized()
	return (p.Page - 1) * p.Limit
}

func (p Params) normalized() Params {
	if p.Page < 1 {
		p.Page = 1
	}
	if p.Limit < 1 {
		p.Limit = defaultLimit
	}
	return p
}

// Meta describes the position of a page in the whole list.
type Meta struct {
	Total    int64 `json:"total"`
	Page     int   `json:"page"`
	Limit    int   `json:"limit"`
	LastPage int64 `json:"last_page"`
}

// Page is a response with one page of a list.
type Page[T any] struct {
	Data []T  `json:"data"`
	Meta Meta `json:"meta"`
}

// NewPage builds the response for the rows of a page. total counts every row of
// the list. A nil data becomes an empty JSON array.
func NewPage[T any](data []T, total int64, p Params) Page[T] {
	p = p.normalized()
	limit := int64(p.Limit)
	last := total / limit
	if total%limit > 0 {
		last++
	}
	return Page[T]{Data: notNil(data), Meta: Meta{Total: total, Page: p.Page, Limit: p.Limit, LastPage: last}}
}

func notNil[T any](data []T) []T {
	if data == nil {
		return []T{}
	}
	return data
}

// Option configures FromQuery and CursorFromQuery.
type Option func(*options)

type options struct {
	defaultLimit, maxLimit int
	limitAlias             string
}

// WithLimits changes the default and the maximum page size, 20 and 200.
func WithLimits(defaultLimit, maxLimit int) Option {
	return func(o *options) { o.defaultLimit, o.maxLimit = defaultLimit, maxLimit }
}

// WithLimitAlias accepts another name for limit, such as "size". If both come, limit wins.
func WithLimitAlias(name string) Option {
	return func(o *options) { o.limitAlias = name }
}

func newOptions(opts []Option) options {
	o := options{defaultLimit: defaultLimit, maxLimit: maxLimit}
	for _, opt := range opts {
		opt(&o)
	}
	return o
}

// FromQuery reads page and limit. A missing or empty parameter takes its default.
// It returns a 400 VALIDATION_FAILED with one message per invalid parameter. The page
// and the offset have to fit in 32 bits, as in the services in other languages.
func FromQuery(q url.Values, opts ...Option) (Params, error) {
	o := newOptions(opts)
	var p Params
	var messages []string
	p.Page, messages = readInt(q, "page", 1, math.MaxInt32, messages)
	p.Limit, messages = o.readLimit(q, messages)
	if len(messages) == 0 && p.Page-1 > math.MaxInt32/p.Limit {
		messages = append(messages, "page is too large")
	}
	if len(messages) > 0 {
		return Params{}, invalid(messages...)
	}
	return p, nil
}

func (o options) readLimit(q url.Values, messages []string) (int, []string) {
	name := "limit"
	if q.Get(name) == "" && o.limitAlias != "" {
		name = o.limitAlias
	}
	return readInt(q, name, o.defaultLimit, o.maxLimit, messages)
}

func readInt(q url.Values, name string, def, highest int, messages []string) (int, []string) {
	parsed, err := strconv.ParseInt(cmp.Or(q.Get(name), strconv.Itoa(def)), 10, 32)
	n := int(parsed)
	switch {
	case err != nil:
		messages = append(messages, name+" must be an integer")
	case n < 1:
		messages = append(messages, name+" must be at least 1")
	case n > highest:
		messages = append(messages, fmt.Sprintf("%s must be at most %d", name, highest))
	}
	return n, messages
}

func invalid(messages ...string) *errors.ErrorResponse {
	return errors.New(http.StatusBadRequest, errors.ValidationErrorCode, messages)
}
