package pagination

import (
	"encoding/json"
	"errors"
	"net/url"
	"reflect"
	"testing"

	apperrors "github.com/juanMaAV92/go-utils/errors"
)

func query(t *testing.T, raw string) url.Values {
	t.Helper()
	q, err := url.ParseQuery(raw)
	if err != nil {
		t.Fatal(err)
	}
	return q
}

// assertInvalid checks for a 400 VALIDATION_FAILED and, if given, its exact messages.
func assertInvalid(t *testing.T, err error, messages ...string) {
	t.Helper()
	var e *apperrors.ErrorResponse
	if !errors.As(err, &e) || e.HttpCode != 400 || e.Code != "VALIDATION_FAILED" || len(e.Messages) == 0 {
		t.Fatalf("got %v, want a 400 VALIDATION_FAILED", err)
	}
	if len(messages) > 0 && !reflect.DeepEqual(e.Messages, messages) {
		t.Errorf("messages = %q, want %q", e.Messages, messages)
	}
}

func TestFromQuery(t *testing.T) {
	cases := []struct {
		raw    string
		want   Params
		offset int
	}{
		{"", Params{1, 20}, 0},
		{"page=3&limit=50", Params{3, 50}, 100},
		{"limit=200", Params{1, 200}, 0},
		{"page=&limit=", Params{1, 20}, 0},
	}
	for _, c := range cases {
		got, err := FromQuery(query(t, c.raw))
		if err != nil || got != c.want || got.Offset() != c.offset {
			t.Errorf("%q: got %+v offset %d, %v", c.raw, got, got.Offset(), err)
		}
	}
}

func TestFromQuery_Invalid(t *testing.T) {
	cases := []struct {
		raw      string
		messages []string
	}{
		{"page=0", []string{"page must be at least 1"}},
		{"page=-1", []string{"page must be at least 1"}},
		{"page=x", []string{"page must be an integer"}},
		{"limit=0", []string{"limit must be at least 1"}},
		{"limit=201", []string{"limit must be at most 200"}},
		{"page=x&limit=0", []string{"page must be an integer", "limit must be at least 1"}},
		{"page=2147483647&limit=2", []string{"page is too large"}},
		{"page=2147483648", []string{"page must be an integer"}},
		{"page=99999999999999999999", []string{"page must be an integer"}},
	}
	for _, c := range cases {
		t.Run(c.raw, func(t *testing.T) {
			got, err := FromQuery(query(t, c.raw))
			assertInvalid(t, err, c.messages...)
			if got != (Params{}) {
				t.Errorf("got %+v with an error", got)
			}
		})
	}
}

func TestFromQuery_Options(t *testing.T) {
	limits, alias := WithLimits(10, 50), WithLimitAlias("size")
	cases := []struct {
		raw  string
		want int
	}{{"", 10}, {"size=30", 30}, {"limit=40&size=x", 40}}
	for _, c := range cases {
		if got, err := FromQuery(query(t, c.raw), limits, alias); err != nil || got.Limit != c.want {
			t.Errorf("%q: got %+v, %v", c.raw, got, err)
		}
	}
	_, err := FromQuery(query(t, "size=51"), limits, alias)
	assertInvalid(t, err, "size must be at most 50")
}

func TestNewPage(t *testing.T) {
	cases := []struct {
		name  string
		total int64
		p     Params
		want  Meta
	}{
		{"rounds up", 41, Params{2, 20}, Meta{41, 2, 20, 3}},
		{"exact", 40, Params{1, 20}, Meta{40, 1, 20, 2}},
		{"empty", 0, Params{1, 20}, Meta{0, 1, 20, 0}},
		{"zero params", 41, Params{}, Meta{41, 1, 20, 3}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := NewPage([]int{1}, c.total, c.p).Meta; got != c.want {
				t.Errorf("got %+v, want %+v", got, c.want)
			}
		})
	}
	b, err := json.Marshal(NewPage[int](nil, 0, Params{1, 20}))
	if want := `{"data":[],"meta":{"total":0,"page":1,"limit":20,"last_page":0}}`; err != nil || string(b) != want {
		t.Errorf("got %s, %v", b, err)
	}
	if got := (Params{}).Offset(); got != 0 {
		t.Errorf("offset of zero params = %d", got)
	}
}
