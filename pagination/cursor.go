package pagination

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"io"
	"net/url"
)

const maxCursorLength = 1024

// CursorParams is where to continue from, empty for the first page, and how many
// rows to return.
type CursorParams struct {
	Cursor string
	Limit  int
}

// CursorMeta carries the cursor of the next page. There is none on the last page.
type CursorMeta struct {
	Limit      int    `json:"limit"`
	NextCursor string `json:"next_cursor,omitempty"`
}

// CursorPage is a response with the rows that follow a cursor.
type CursorPage[T any] struct {
	Data []T        `json:"data"`
	Meta CursorMeta `json:"meta"`
}

// CursorFromQuery reads cursor and limit. The cursor is checked by DecodeCursor.
func CursorFromQuery(q url.Values, opts ...Option) (CursorParams, error) {
	limit, messages := newOptions(opts).readLimit(q, nil)
	if len(messages) > 0 {
		return CursorParams{}, invalid(messages...)
	}
	return CursorParams{Cursor: q.Get("cursor"), Limit: limit}, nil
}

// EncodeCursor turns the sort key of a row into text that is safe in a URL. The
// client can read and change it, so it must not hold secrets or grant access.
func EncodeCursor[K any](key K) (string, error) {
	b, err := json.Marshal(key)
	if err != nil {
		return "", fmt.Errorf("pagination: encode cursor: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// DecodeCursor is the inverse of EncodeCursor. It returns a 400 VALIDATION_FAILED
// if the cursor is not valid.
func DecodeCursor[K any](cursor string) (K, error) {
	var key, zero K
	if len(cursor) > maxCursorLength {
		return zero, invalidCursor(stderrors.New("cursor too long"))
	}
	b, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return zero, invalidCursor(err)
	}
	if string(b) == "null" {
		return zero, invalidCursor(stderrors.New("null cursor"))
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&key); err != nil {
		return zero, invalidCursor(err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return zero, invalidCursor(stderrors.New("data after the cursor"))
	}
	return key, nil
}

func invalidCursor(cause error) error {
	return invalid("cursor is invalid").WithCause(cause)
}

// NewCursorPage builds the response from up to limit+1 rows: the extra row only
// tells that there are more. key returns the sort key of a row.
func NewCursorPage[T, K any](rows []T, limit int, key func(T) K) (CursorPage[T], error) {
	if limit < 1 {
		return CursorPage[T]{}, fmt.Errorf("pagination: limit must be at least 1, got %d", limit)
	}
	page := CursorPage[T]{Data: notNil(rows), Meta: CursorMeta{Limit: limit}}
	if len(rows) <= limit {
		return page, nil
	}
	page.Data = rows[:limit]
	next, err := EncodeCursor(key(rows[limit-1]))
	if err != nil {
		return CursorPage[T]{}, err
	}
	page.Meta.NextCursor = next
	return page, nil
}
