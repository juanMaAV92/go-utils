package postgres

import (
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/juanMaAV92/go-utils/pagination"
	"github.com/juanMaAV92/go-utils/web"
)

var sortable = map[string]string{"name": "name", "date": "created_at"}

func TestFilter_Build(t *testing.T) {
	for name, tt := range map[string]struct {
		filter *Filter
		base   string
		given  []any
		sql    string
		args   []any
	}{
		"nothing": {NewFilter(), "SELECT 1", nil, "SELECT 1", nil},
		"everything": {
			NewFilter().And("a = ?", 1).AndIf(false, "b = ?", 2).AndIf(true, "c = ? OR d = ?", 3, 4).
				Sort("-date", sortable).OrderBy("id").Limit(5),
			"SELECT * FROM t", nil,
			"SELECT * FROM t WHERE (a = $1) AND (c = $2 OR d = $3) ORDER BY created_at DESC, id LIMIT $4", []any{1, 3, 4, 5},
		},
		"base with arguments": {
			NewFilter().And("a = ?", 2), "SELECT * FROM (SELECT * FROM t WHERE x = $1) q", []any{1},
			"SELECT * FROM (SELECT * FROM t WHERE x = $1) q WHERE (a = $2)", []any{1, 2},
		},
		"page": {
			NewFilter().Page(pagination.Params{Page: 3, Limit: 10}), "SELECT * FROM t", nil,
			"SELECT * FROM t LIMIT $1 OFFSET $2", []any{10, 20},
		},
	} {
		t.Run(name, func(t *testing.T) {
			sql, args, err := tt.filter.Build(tt.base, tt.given...)
			if sql = strings.Join(strings.Fields(sql), " "); err != nil || sql != tt.sql || len(args) != len(tt.args) {
				t.Fatalf("got %s, %v, %v", sql, args, err)
			}
			for i := range args {
				if args[i] != tt.args[i] {
					t.Errorf("got %v", args)
				}
			}
		})
	}
	if _, _, err := NewFilter().And("a = ?").Build("SELECT 1"); err == nil {
		t.Error("a missing argument is not an error")
	}
	if _, _, err := NewFilter().Limit(-1).Build("SELECT 1"); err == nil {
		t.Error("a negative limit is not an error")
	}
}

func TestFilter_BuildTwice(t *testing.T) {
	f := NewFilter().And("a = ?", 1)
	args := make([]any, 1, 10)
	first, _, _ := f.Build("SELECT $1", args...)
	second, _, _ := f.Build("SELECT $1", args...)
	if first != second || args[:2][1] != nil {
		t.Errorf("got %s and %s, %v", first, second, args[:2])
	}
}

func TestFilter_Sort(t *testing.T) {
	order := func(value string) (string, error) {
		sql, _, err := NewFilter().Sort(value, sortable).OrderBy("id").Build("X")
		return strings.Join(strings.Fields(sql), " "), err
	}
	for value, want := range map[string]string{"": "X ORDER BY id", "name": "X ORDER BY name, id", "-date": "X ORDER BY created_at DESC, id"} {
		if got, err := order(value); err != nil || got != want {
			t.Errorf("%q: got %s, %v", value, got, err)
		}
	}
	for _, value := range []string{"name;drop table users", "-", "--name", "created_at", "NAME", " name"} {
		got, err := order(value)
		if err == nil || got != "" {
			t.Errorf("%q: got %s, %v", value, got, err)
			continue
		}
		resp := web.ToErrorResponse(err)
		if resp.HttpCode != http.StatusBadRequest || strings.Contains(err.Error(), "drop") || !strings.Contains(strings.Join(resp.Messages, " "), "date, name") {
			t.Errorf("%q: got %v", value, resp)
		}
	}
}

func TestContains(t *testing.T) {
	db, _ := open(t, `CREATE TABLE notes (body text); INSERT INTO notes VALUES ('Saldo 50%_a\ final'), ('saldo 50xya\'), ('50%')`)
	got, err := Many[string](t.Context(), db, "SELECT body FROM notes WHERE body ILIKE $1", Contains(`50%_A\`))
	if err != nil || !reflect.DeepEqual(got, []string{`Saldo 50%_a\ final`}) {
		t.Errorf("got %q, %v", got, err)
	}
}

func TestPaginate(t *testing.T) {
	db, _ := open(t, people+`; CREATE TABLE pets (owner bigint, name text);
		INSERT INTO pets SELECT 1 + i % 2, 'pet' || i FROM generate_series(1, 25) i`)
	base := "SELECT p.id, pets.name FROM people p JOIN pets ON owner = p.id AND p.id > $1"
	page := func(n, limit int) pagination.Page[person] {
		t.Helper()
		f := NewFilter().And("pets.name LIKE ?", "pet%").OrderBy("pets.name").Page(pagination.Params{Page: n, Limit: limit})
		got, err := Paginate[person](t.Context(), db, f, base, 0)
		if err != nil {
			t.Fatal(err)
		}
		if got.Data == nil || got.Meta.Total != 25 || got.Meta.Page != n || got.Meta.Limit != limit {
			t.Errorf("page %d: got %+v", n, got)
		}
		return got
	}
	for _, tt := range []struct{ page, limit, rows int }{{1, 10, 10}, {3, 10, 5}, {4, 10, 0}, {1, 25, 25}, {1, 50, 25}} {
		if got := page(tt.page, tt.limit); len(got.Data) != tt.rows {
			t.Errorf("page %d of %d: %d rows", tt.page, tt.limit, len(got.Data))
		}
	}
	empty, err := Paginate[person](t.Context(), db, NewFilter().And("false").Page(pagination.Params{}), base, 0)
	if err != nil || empty.Meta.Total != 0 || len(empty.Data) != 0 {
		t.Errorf("got %+v, %v", empty, err)
	}
}

func TestPaginate_Fails(t *testing.T) {
	db, log := open(t, people)
	if _, err := Paginate[person](t.Context(), db, NewFilter(), "SELECT id, name FROM people"); err == nil || !strings.Contains(err.Error(), "Page") {
		t.Errorf("without a page: %v", err)
	}
	bad := NewFilter().Sort("x", sortable).Page(pagination.Params{})
	if _, err := Paginate[person](t.Context(), db, bad, "SELECT id, name FROM people"); web.ToErrorResponse(err).HttpCode != http.StatusBadRequest {
		t.Errorf("got %v", err)
	}
	if len(log.Entries()) != 0 {
		t.Errorf("log: %s", log.Text())
	}
	twice := NewFilter().And("id = ?", 1).Page(pagination.Params{})
	if _, err := Paginate[person](t.Context(), db, twice, "SELECT id, name FROM people WHERE id = 1"); err == nil {
		t.Error("two WHERE are not an error")
	} else if e, ok := errors.AsType[*Error](err); !ok || e.Code != "42601" {
		t.Errorf("got %v", err)
	}
}

func TestGroupBy_Relations(t *testing.T) {
	type pet struct {
		Owner int64  `db:"owner"`
		Name  string `db:"name"`
	}
	db, _ := open(t, people+`; CREATE TABLE pets (owner bigint, name text); INSERT INTO pets VALUES (1, 'a'), (2, 'b'), (1, 'c')`)
	pets, err := Many[pet](t.Context(), db, "SELECT owner, name FROM pets WHERE owner = ANY($1) ORDER BY name", []int64{1, 2, 3})
	if err != nil {
		t.Fatal(err)
	}
	got := GroupBy(pets, func(p pet) int64 { return p.Owner })
	if want := map[int64][]pet{1: {{1, "a"}, {1, "c"}}, 2: {{2, "b"}}}; !reflect.DeepEqual(got, want) || len(got[3]) != 0 {
		t.Errorf("got %v", got)
	}
}
