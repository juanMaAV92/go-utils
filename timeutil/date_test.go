package timeutil

import (
	"encoding/json"
	"testing"
	"time"
)

func date(y int, m time.Month, d int) Date { return Date{Year: y, Month: m, Day: d} }

func TestDate_JSON(t *testing.T) {
	type doc struct {
		Day Date `json:"day"`
	}
	for text, want := range map[string]Date{`{"day":"2026-02-28"}`: date(2026, 2, 28), `{"day":null}`: {}} {
		var got doc
		if err := json.Unmarshal([]byte(text), &got); err != nil || got.Day != want {
			t.Errorf("%s: got %v, %v", text, got, err)
		}
		if out, err := json.Marshal(got); err != nil || string(out) != text {
			t.Errorf("got %s, %v, want %s", out, err, text)
		}
	}
	for _, text := range []string{`"2026-02-30"`, `"2026-2-3"`, `""`, `5`, `"2026-02-28T00:00:00Z"`} {
		got := date(2020, 1, 1)
		if err := json.Unmarshal([]byte(text), &got); err == nil || got != date(2020, 1, 1) {
			t.Errorf("%s: got %v, %v; want an error and the old value", text, got, err)
		}
	}
	if out, err := json.Marshal(map[Date]int{date(2026, 1, 2): 1}); err != nil || string(out) != `{"2026-01-02":1}` {
		t.Errorf("as a map key: %s, %v", out, err)
	}
}

func TestDate_Text(t *testing.T) {
	var d Date
	if err := d.UnmarshalText([]byte("2026-02-28")); err != nil || d != date(2026, 2, 28) {
		t.Errorf("got %v, %v", d, err)
	}
	if err := d.UnmarshalText(nil); err == nil {
		t.Error("an empty text is not a date")
	}
	if out, err := (Date{}).MarshalText(); err != nil || len(out) != 0 {
		t.Errorf("got %q, %v", out, err)
	}
}

func TestNewDate(t *testing.T) {
	if d, err := NewDate(2028, time.February, 29); err != nil || d.String() != "2028-02-29" {
		t.Errorf("got %v, %v", d, err)
	}
	for _, c := range [][3]int{{2026, 2, 30}, {2026, 13, 1}, {2026, 0, 1}, {2026, 1, 0}, {0, 1, 1}, {10000, 1, 1}} {
		if d, err := NewDate(c[0], time.Month(c[1]), c[2]); err == nil || !d.IsZero() {
			t.Errorf("%v: got %v, %v", c, d, err)
		}
	}
}

func TestDate_Arithmetic(t *testing.T) {
	if got := date(2026, 12, 31).AddDays(1); got != date(2027, 1, 1) {
		t.Errorf("got %v", got)
	}
	bogota := time.FixedZone("-05", -5*3600)
	late := time.Date(2026, 3, 4, 23, 0, 0, 0, bogota)
	if got := DateOf(late); got != date(2026, 3, 4) {
		t.Errorf("got %v", got)
	}
	if got := date(2026, 3, 4).Time(bogota); !got.Equal(time.Date(2026, 3, 4, 0, 0, 0, 0, bogota)) {
		t.Errorf("got %v", got)
	}
	if DateOf(time.Time{}).IsZero() == false {
		t.Error("the zero time gives the zero date")
	}
	a, b := date(2026, 1, 31), date(2026, 2, 1)
	if a.Compare(b) != -1 || b.Compare(a) != 1 || a.Compare(a) != 0 {
		t.Error("wrong order")
	}
}

func TestDate_SQL(t *testing.T) {
	want := date(2026, 2, 28)
	for _, src := range []any{time.Date(2026, 2, 28, 0, 0, 0, 0, time.UTC), "2026-02-28", []byte("2026-02-28")} {
		var d Date
		if err := d.Scan(src); err != nil || d != want {
			t.Errorf("%T: got %v, %v", src, d, err)
		}
	}
	d := want
	if err := d.Scan(nil); err != nil || !d.IsZero() {
		t.Errorf("got %v, %v", d, err)
	}
	if err := d.Scan(5); err == nil {
		t.Error("expected an error")
	}
	if v, err := want.Value(); err != nil || v != "2026-02-28" {
		t.Errorf("got %v, %v", v, err)
	}
	if v, err := (Date{}).Value(); err != nil || v != nil {
		t.Errorf("got %v, %v", v, err)
	}
}
