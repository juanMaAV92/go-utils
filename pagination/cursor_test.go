package pagination

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"
)

type key struct {
	At time.Time
	ID string
}

func TestCursorFromQuery(t *testing.T) {
	got, err := CursorFromQuery(query(t, "cursor=abc&limit=5"))
	if err != nil || got != (CursorParams{"abc", 5}) {
		t.Errorf("got %+v, %v", got, err)
	}
	if got, err := CursorFromQuery(nil); err != nil || got != (CursorParams{"", 20}) {
		t.Errorf("got %+v, %v", got, err)
	}
	_, err = CursorFromQuery(query(t, "limit=201"))
	assertInvalid(t, err, "limit must be at most 200")
}

func TestCursor_RoundTrip(t *testing.T) {
	want := key{time.Date(2026, 12, 31, 10, 0, 0, 123456789, time.UTC), "ñ/+?"}
	cursor, err := EncodeCursor(want)
	if err != nil {
		t.Fatal(err)
	}
	if url.QueryEscape(cursor) != cursor {
		t.Errorf("%q needs escaping in a URL", cursor)
	}
	got, err := DecodeCursor[key](cursor)
	if err != nil || got != want {
		t.Errorf("got %+v, %v", got, err)
	}
}

func TestDecodeCursor_Invalid(t *testing.T) {
	enc := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	for name, cursor := range map[string]string{
		"empty":         "",
		"broken base64": "%%%",
		"not json":      enc("hello"),
		"other shape":   enc(`{"other":1}`),
		"other type":    enc(`[1]`),
		"null":          enc(`null`),
		"trailing data": enc(`{"ID":"a"} {}`),
		"too long":      enc(`{"ID":"` + strings.Repeat("a", 1024) + `"}`),
	} {
		t.Run(name, func(t *testing.T) {
			got, err := DecodeCursor[key](cursor)
			assertInvalid(t, err, "cursor is invalid")
			if got != (key{}) {
				t.Errorf("got %+v with an error", got)
			}
		})
	}
}

func TestNewCursorPage(t *testing.T) {
	rows := make([]int, 21)
	for i := range rows {
		rows[i] = i + 1
	}
	self := func(n int) int { return n }

	page, err := NewCursorPage(rows, 20, self)
	if err != nil || len(page.Data) != 20 || page.Meta.Limit != 20 {
		t.Fatalf("got %+v, %v", page, err)
	}
	if last, err := DecodeCursor[int](page.Meta.NextCursor); err != nil || last != 20 {
		t.Errorf("cursor points to %d, %v", last, err)
	}

	page, err = NewCursorPage(rows[:20], 20, self)
	if err != nil || len(page.Data) != 20 || page.Meta.NextCursor != "" {
		t.Errorf("last page: got %+v, %v", page, err)
	}

	empty, err := NewCursorPage[int](nil, 20, self)
	b, _ := json.Marshal(empty)
	if want := `{"data":[],"meta":{"limit":20}}`; err != nil || string(b) != want {
		t.Errorf("got %s, %v", b, err)
	}
	if _, err := NewCursorPage(rows, 0, self); err == nil {
		t.Error("a limit below 1 should fail")
	}
}
