package web

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/juanMaAV92/go-utils/errors"
	"github.com/juanMaAV92/go-utils/timeutil"
)

const (
	idA = "11111111-1111-4111-8111-111111111111"
	idB = "22222222-2222-4222-8222-222222222222"
)

func query(raw string) *QueryReader { return Query(httptest.NewRequest("GET", "/?"+raw, nil)) }

func TestQuery_Values(t *testing.T) {
	yes, no := true, false
	a, b := uuid.MustParse(idA), uuid.MustParse(idB)
	day := timeutil.Date{Year: 2026, Month: 2, Day: 28}
	for name, c := range map[string]struct {
		raw       string
		read      func(q *QueryReader) any
		want, def any // def: absent or blank
	}{
		"string": {"x=ana%20b", func(q *QueryReader) any { return q.String("x", "d") }, "ana b", "d"},
		"int":    {"x=-5", func(q *QueryReader) any { return q.Int("x", 9) }, -5, 9},
		"true":   {"x=1", func(q *QueryReader) any { return q.Bool("x") }, &yes, (*bool)(nil)},
		"false":  {"x=false", func(q *QueryReader) any { return q.Bool("x") }, &no, (*bool)(nil)},
		"uuid":   {"x=" + idA, func(q *QueryReader) any { return q.UUID("x") }, &a, (*uuid.UUID)(nil)},
		"date":   {"x=2026-02-28", func(q *QueryReader) any { return q.Date("x") }, &day, (*timeutil.Date)(nil)},
		"enum":   {"x=asc", func(q *QueryReader) any { return q.Enum("x", "desc", "asc", "desc") }, "asc", "desc"},
		"list":   {"x=1,,2&x=%203%20", func(q *QueryReader) any { return q.List("x") }, []string{"1", "2", "3"}, []string(nil)},
		"uuids":  {"x=" + idB + "," + idA + "&x=" + idB, func(q *QueryReader) any { return q.UUIDs("x", 2) }, []uuid.UUID{b, a}, []uuid.UUID(nil)},
	} {
		t.Run(name, func(t *testing.T) {
			for raw, want := range map[string]any{c.raw: c.want, "": c.def, "x=": c.def, "x=%20": c.def} {
				q := query(raw)
				if got := c.read(q); !reflect.DeepEqual(got, want) || q.Err() != nil {
					t.Errorf("%q: got %v, %v, want %v", raw, got, q.Err(), want)
				}
			}
		})
	}
}

func TestQuery_AllErrorsTogether(t *testing.T) {
	q := query("active=quizas&id=xyz&from=2026-02-30&n=1.5&sort=up&ids=a")
	q.Required("name")
	q.Bool("active")
	q.UUID("id")
	q.Date("from")
	q.Int("n", 0)
	q.Enum("sort", "", "asc", "desc")
	q.UUIDs("ids", 5)
	resp := ToErrorResponse(q.Err())
	if resp.HttpCode != 400 || resp.Code != errors.ValidationErrorCode {
		t.Fatalf("got %v", resp)
	}
	want := []string{
		"name is required",
		"active must be true or false",
		"id must be a valid UUID",
		"from must be a date with the format YYYY-MM-DD",
		"n must be an integer",
		"sort must be one of: asc, desc",
		"ids must contain only valid UUIDs",
	}
	if !reflect.DeepEqual(resp.Messages, want) {
		t.Errorf("got %q", resp.Messages)
	}
}

func TestQuery_Bool(t *testing.T) {
	for _, raw := range []string{"yes", "2", "t", "TRUEE"} {
		q := query("x=" + raw)
		if got := q.Bool("x"); got != nil || q.Err() == nil {
			t.Errorf("%s: got %v, %v", raw, got, q.Err())
		}
	}
}

func TestQuery_UUIDsLimit(t *testing.T) {
	q := query("x=" + idA + "," + idB)
	if got := q.UUIDs("x", 1); got != nil || !strings.Contains(q.Err().Error(), "at most 1") {
		t.Errorf("got %v, %v", got, q.Err())
	}
}

func TestPathUUID(t *testing.T) {
	m := NewMux(nil)
	m.Handle("GET /users/{id}", func(w http.ResponseWriter, r *http.Request) error {
		id, err := PathUUID(r, "id")
		if err != nil {
			return err
		}
		return JSON(w, 200, id)
	})
	if w := serve(m, "GET", "/users/"+idA, ""); w.Body.String() != `"`+idA+`"` {
		t.Errorf("got %s", w.Body)
	}
	body := wantError(t, serve(m, "GET", "/users/7", ""), 400, "VALIDATION_FAILED")
	if len(body.Messages) != 1 || body.Messages[0] != "id must be a valid UUID" {
		t.Errorf("got %q", body.Messages)
	}
}
