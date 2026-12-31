package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/juanMaAV92/go-utils/timeutil"
)

type person struct {
	ID   int64  `db:"id"`
	Name string `db:"name,omitzero"`
}

const people = `CREATE TABLE people (id bigint PRIMARY KEY, name text);
INSERT INTO people VALUES (1, 'Ana'), (2, 'Luis'), (3, NULL)`

func checkOne[T any](t *testing.T, db *DB, want T, sql string, args ...any) {
	t.Helper()
	got, err := One[T](t.Context(), db, sql, args...)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("%s: got %v, %v", sql, got, err)
	}
}

func TestOne(t *testing.T) {
	db, _ := open(t, people)
	id := uuid.New()
	day, _ := timeutil.NewDate(2026, time.March, 1)
	name := "Ana"
	checkOne(t, db, person{1, "Ana"}, "SELECT id, name FROM people WHERE id = $1", 1)
	checkOne(t, db, int64(3), "SELECT count(*) FROM people")
	checkOne(t, db, "Ana", "SELECT name FROM people WHERE id = 1")
	checkOne(t, db, &name, "SELECT name FROM people WHERE id = 1")
	checkOne(t, db, (*string)(nil), "SELECT name FROM people WHERE id = 3")
	checkOne(t, db, id, "SELECT $1::uuid", id)
	checkOne(t, db, day, "SELECT $1::date", day)
	checkOne(t, db, []string{"a", "b"}, "SELECT $1::text[]", []string{"a", "b"})
	checkOne(t, db, netip.MustParseAddr("10.0.0.1"), "SELECT '10.0.0.1'::inet")

	when := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	if got, err := One[time.Time](t.Context(), db, "SELECT $1::timestamptz", when); err != nil || !got.Equal(when) {
		t.Errorf("got %v, %v", got, err)
	}
}

func TestOne_Fails(t *testing.T) {
	db, log := open(t, people)
	if _, err := One[person](t.Context(), db, "SELECT id, name FROM people WHERE id = 9"); !errors.Is(err, ErrNotFound) {
		t.Errorf("no rows: got %v", err)
	}
	if len(log.Entries()) != 0 {
		t.Errorf("not finding a row was logged: %s", log.Text())
	}
	if _, err := One[person](t.Context(), db, "SELECT id, name FROM people WHERE id < 3"); !errors.Is(err, ErrTooManyRows) {
		t.Errorf("two rows: got %v", err)
	}
	for want, sql := range map[string]string{
		"name":     "SELECT id, name FROM people WHERE id = 3",
		"nickname": "SELECT id, name, 'x' AS nickname FROM people WHERE id = 1",
		"id":       "SELECT name FROM people WHERE id = 1",
	} {
		if _, err := One[person](t.Context(), db, sql); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %q is not in %v", sql, want, err)
		}
	}
	if _, err := One[*person](t.Context(), db, "SELECT id, name FROM people WHERE id = 1"); err == nil || !strings.Contains(err.Error(), "pointer") {
		t.Errorf("a pointer to a struct: got %v", err)
	}
}

func TestMany(t *testing.T) {
	db, _ := open(t, people)
	got, err := Many[person](t.Context(), db, "SELECT id, name FROM people WHERE id = ANY($1) ORDER BY id", []int64{1, 2})
	if err != nil || !reflect.DeepEqual(got, []person{{1, "Ana"}, {2, "Luis"}}) {
		t.Errorf("got %v, %v", got, err)
	}
}

func TestMany_Empty(t *testing.T) {
	db, _ := open(t, people)
	got, err := Many[person](t.Context(), db, "SELECT id, name FROM people WHERE false")
	if raw, _ := json.Marshal(got); err != nil || string(raw) != "[]" {
		t.Errorf("got %s, %v", raw, err)
	}
}

func TestExec_Count(t *testing.T) {
	db, _ := open(t, people+`; CREATE TABLE pets (owner bigint); INSERT INTO pets VALUES (1), (1), (2)`)
	n, err := Exec(t.Context(), db, "UPDATE people SET name = $1 WHERE id > $2", "x", 1)
	if err != nil || n != 2 {
		t.Errorf("got %d, %v", n, err)
	}
	n, err = Count(t.Context(), db, "SELECT count(*) FROM people p JOIN pets ON owner = p.id WHERE p.id = $1", 1)
	if err != nil || n != 2 {
		t.Errorf("got %d, %v", n, err)
	}
}

func TestJSONB(t *testing.T) {
	type settings struct {
		Theme string `json:"theme"`
	}
	type row struct {
		S settings       `db:"s"`
		M map[string]any `db:"m"`
		L []settings     `db:"l"`
		N *settings      `db:"n"`
	}
	db, _ := open(t, `CREATE TABLE docs (s jsonb, m jsonb, l jsonb, n jsonb)`)
	want := row{settings{"dark"}, map[string]any{"a": "b"}, []settings{{"x"}, {"y"}}, nil}
	got, err := One[row](t.Context(), db, "INSERT INTO docs VALUES ($1, $2, $3, $4) RETURNING *", want.S, want.M, want.L, want.N)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, %v", got, err)
	}
}

func TestCancel_StopsQuery(t *testing.T) {
	db, _ := open(t, "", func(c *Config) { c.MaxPoolSize = 2 })
	running := func() bool {
		n, err := Count(t.Context(), db, "SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND state = 'active' AND query = 'SELECT pg_sleep(60)'")
		if err != nil {
			t.Fatal(err)
		}
		return n == 1
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	failed := make(chan error, 1)
	go func() {
		_, err := Exec(ctx, db, "SELECT pg_sleep(60)")
		failed <- err
	}()
	eventually(t, "the query runs", running)
	cancel()
	if err := <-failed; !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
	eventually(t, "the query stops", func() bool { return !running() })
	if err := db.Ping(t.Context()); err != nil {
		t.Errorf("the pool stopped working: %v", err)
	}
}
