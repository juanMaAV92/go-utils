package postgres

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestInsert(t *testing.T) {
	db, _ := open(t, clientsTable)
	c := client{Name: "Ana", Order: 3, Loaded: "kept", private: 5}
	if err := clients.Insert(t.Context(), db, &c); err != nil {
		t.Fatal(err)
	}
	if c.ID != 1 || c.Active || c.Visits != 7 || c.Version != 1 || c.Shout != "ANA" || c.CreatedAt.IsZero() || c.UpdatedAt.IsZero() {
		t.Errorf("got %+v", c)
	}
	if c.Notes != nil || c.DeletedAt != nil || c.Order != 3 || c.Loaded != "kept" || c.private != 5 {
		t.Errorf("got %+v", c)
	}
	stored, err := One[client](t.Context(), db, "SELECT * FROM app.clients")
	stored.Loaded, stored.private = c.Loaded, c.private
	if err != nil || !reflect.DeepEqual(stored, c) {
		t.Errorf("stored %+v, %v", stored, err)
	}

	notes := "x"
	given := client{ID: 50, Name: "Luis", Visits: 2, Notes: &notes}
	if err := clients.Insert(t.Context(), db, &given); err != nil {
		t.Fatal(err)
	}
	if given.ID != 50 || given.Visits != 2 || *given.Notes != "x" {
		t.Errorf("got %+v", given)
	}
}

func TestInsert_AllDefaults(t *testing.T) {
	type row struct {
		ID int `db:"id,omitzero"`
	}
	db, _ := open(t, `CREATE TABLE only_id (id serial)`)
	var r row
	if err := NewTable[row]("only_id").Insert(t.Context(), db, &r); err != nil || r.ID != 1 {
		t.Errorf("got %+v, %v", r, err)
	}
}

func TestInsert_InTx(t *testing.T) {
	db, _ := open(t, clientsTable, onePlace)
	err := db.Tx(t.Context(), func(ctx context.Context) error {
		if err := clients.Insert(ctx, db, &client{Name: "Ana"}); err != nil {
			t.Error(err)
		}
		return errBoom
	})
	if n, countErr := Count(t.Context(), db, "SELECT count(*) FROM app.clients"); !errors.Is(err, errBoom) || countErr != nil || n != 0 {
		t.Errorf("%d rows, %v, %v", n, err, countErr)
	}
}

func TestInsert_FailureKeepsRow(t *testing.T) {
	db, _ := open(t, clientsTable)
	if err := clients.Insert(t.Context(), db, &client{Name: "Ana"}); err != nil {
		t.Fatal(err)
	}
	c := client{Name: "Ana", Visits: 3}
	if err := clients.Insert(t.Context(), db, &c); !errors.Is(err, ErrDuplicateRecord) {
		t.Errorf("got %v", err)
	}
	if !reflect.DeepEqual(c, client{Name: "Ana", Visits: 3}) {
		t.Errorf("got %+v", c)
	}
}

const skipTrigger = `; CREATE FUNCTION skip() RETURNS trigger LANGUAGE plpgsql AS $$
	BEGIN IF NEW.name = 'skip' THEN RETURN NULL; END IF; RETURN NEW; END $$;
	CREATE TRIGGER skip BEFORE INSERT ON app.clients FOR EACH ROW EXECUTE FUNCTION skip()`

func TestInsert_SkippedRow(t *testing.T) {
	db, _ := open(t, clientsTable+skipTrigger)
	err := clients.Insert(t.Context(), db, &client{Name: "skip"})
	if err == nil || errors.Is(err, ErrNotFound) || !strings.Contains(err.Error(), "trigger") {
		t.Errorf("got %v", err)
	}
}

func manyClients(n int) []client {
	rows := make([]client, n)
	for i := range rows {
		rows[i] = client{Name: "c" + strconv.Itoa(i), Order: i, Visits: i % 2} // half take the DEFAULT
	}
	return rows
}

func clientCount(t *testing.T, db *DB) int64 {
	t.Helper()
	n, err := Count(t.Context(), db, "SELECT count(*) FROM app.clients")
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestInsertMany(t *testing.T) {
	db, _ := open(t, clientsTable)
	rows := manyClients(2500)
	if err := clients.InsertMany(t.Context(), db, rows); err != nil {
		t.Fatal(err)
	}
	stored, err := Many[client](t.Context(), db, `SELECT * FROM app.clients ORDER BY "order"`)
	if err != nil || !reflect.DeepEqual(stored, rows) {
		t.Fatalf("what was stored is not what the rows say, %v", err)
	}
	if rows[0].Visits != 7 || rows[1].Visits != 1 || rows[2499].ID == 0 || rows[2499].Shout != "C2499" {
		t.Errorf("got %+v, %+v, %+v", rows[0], rows[1], rows[2499])
	}
	if n, err := Count(t.Context(), db, "SELECT count(*) FROM pg_prepared_statements WHERE statement LIKE 'INSERT%'"); err != nil || n != 0 {
		t.Errorf("%d statements stay in the connection, %v", n, err)
	}
}

func TestInsertMany_AllOrNothing(t *testing.T) {
	db, _ := open(t, clientsTable)
	rows := manyClients(2500)
	rows[2400].Name = rows[0].Name
	before := slices.Clone(rows)
	if err := clients.InsertMany(t.Context(), db, rows); !errors.Is(err, ErrDuplicateRecord) {
		t.Errorf("got %v", err)
	}
	if n := clientCount(t, db); n != 0 || !reflect.DeepEqual(rows, before) {
		t.Errorf("%d rows stored, or the slice changed", n)
	}
}

func TestInsertMany_Nothing(t *testing.T) {
	db, log := open(t, "", func(c *Config) { c.SlowQuery = time.Nanosecond })
	before := len(log.Entries())
	if err := errors.Join(clients.InsertMany(t.Context(), db, nil), clients.InsertMany(t.Context(), db, []client{})); err != nil {
		t.Error(err)
	}
	if n, err := clients.CopyFrom(t.Context(), db, nil); n != 0 || err != nil {
		t.Errorf("got %d, %v", n, err)
	}
	if len(log.Entries()) != before {
		t.Errorf("it made queries: %s", log.Text())
	}
}

func TestInsertMany_ParameterLimit(t *testing.T) {
	type wide struct { // 70 columns × 1000 rows is more than 65,535 parameters
		C0  int `db:"c0"`
		C1  int `db:"c1"`
		C2  int `db:"c2"`
		C3  int `db:"c3"`
		C4  int `db:"c4"`
		C5  int `db:"c5"`
		C6  int `db:"c6"`
		C7  int `db:"c7"`
		C8  int `db:"c8"`
		C9  int `db:"c9"`
		C10 int `db:"c10"`
		C11 int `db:"c11"`
		C12 int `db:"c12"`
		C13 int `db:"c13"`
		C14 int `db:"c14"`
		C15 int `db:"c15"`
		C16 int `db:"c16"`
		C17 int `db:"c17"`
		C18 int `db:"c18"`
		C19 int `db:"c19"`
		C20 int `db:"c20"`
		C21 int `db:"c21"`
		C22 int `db:"c22"`
		C23 int `db:"c23"`
		C24 int `db:"c24"`
		C25 int `db:"c25"`
		C26 int `db:"c26"`
		C27 int `db:"c27"`
		C28 int `db:"c28"`
		C29 int `db:"c29"`
		C30 int `db:"c30"`
		C31 int `db:"c31"`
		C32 int `db:"c32"`
		C33 int `db:"c33"`
		C34 int `db:"c34"`
		C35 int `db:"c35"`
		C36 int `db:"c36"`
		C37 int `db:"c37"`
		C38 int `db:"c38"`
		C39 int `db:"c39"`
		C40 int `db:"c40"`
		C41 int `db:"c41"`
		C42 int `db:"c42"`
		C43 int `db:"c43"`
		C44 int `db:"c44"`
		C45 int `db:"c45"`
		C46 int `db:"c46"`
		C47 int `db:"c47"`
		C48 int `db:"c48"`
		C49 int `db:"c49"`
		C50 int `db:"c50"`
		C51 int `db:"c51"`
		C52 int `db:"c52"`
		C53 int `db:"c53"`
		C54 int `db:"c54"`
		C55 int `db:"c55"`
		C56 int `db:"c56"`
		C57 int `db:"c57"`
		C58 int `db:"c58"`
		C59 int `db:"c59"`
		C60 int `db:"c60"`
		C61 int `db:"c61"`
		C62 int `db:"c62"`
		C63 int `db:"c63"`
		C64 int `db:"c64"`
		C65 int `db:"c65"`
		C66 int `db:"c66"`
		C67 int `db:"c67"`
		C68 int `db:"c68"`
		C69 int `db:"c69"`
	}
	columns := make([]string, 70)
	for i := range columns {
		columns[i] = "c" + strconv.Itoa(i) + " int"
	}
	db, _ := open(t, "CREATE TABLE wide ("+strings.Join(columns, ", ")+")")
	rows := make([]wide, 1000)
	rows[999].C69 = 5
	if err := NewTable[wide]("wide").InsertMany(t.Context(), db, rows); err != nil {
		t.Fatal(err)
	}
	n, err := Count(t.Context(), db, "SELECT count(*) + sum(c69) FROM wide")
	if err != nil || n != 1005 {
		t.Errorf("got %d, %v", n, err)
	}
}

func TestInsertMany_OnlyDefaults(t *testing.T) {
	type row struct {
		ID int `db:"id,omitzero"`
	}
	db, _ := open(t, `CREATE TABLE only_id (id serial)`)
	rows := make([]row, 3)
	if err := NewTable[row]("only_id").InsertMany(t.Context(), db, rows); err != nil || !reflect.DeepEqual(rows, []row{{1}, {2}, {3}}) {
		t.Errorf("got %+v, %v", rows, err)
	}
}

func TestInsertMany_InTx(t *testing.T) {
	db, _ := open(t, clientsTable, onePlace)
	err := db.Tx(t.Context(), func(ctx context.Context) error {
		if err := clients.InsertMany(ctx, db, []client{{Name: "a"}, {Name: "a"}}); !errors.Is(err, ErrDuplicateRecord) {
			t.Errorf("got %v", err)
		}
		return clients.InsertMany(ctx, db, []client{{Name: "a"}, {Name: "b"}})
	})
	if n := clientCount(t, db); err != nil || n != 2 {
		t.Errorf("%d rows, %v", n, err)
	}
}

func TestInsertMany_SkippedRow(t *testing.T) {
	db, _ := open(t, clientsTable+skipTrigger)
	rows := []client{{Name: "a"}, {Name: "skip"}, {Name: "b"}}
	err := clients.InsertMany(t.Context(), db, rows)
	if n := clientCount(t, db); err == nil || !strings.Contains(err.Error(), "trigger") || n != 0 || rows[0].ID != 0 {
		t.Errorf("%d rows, %+v, %v", n, rows, err)
	}
}

func TestCopyFrom(t *testing.T) {
	db, _ := open(t, clientsTable)
	rows := manyClients(10000)
	for i := range rows {
		rows[i].Visits = i + 1
	}
	if n, err := clients.CopyFrom(t.Context(), db, rows); err != nil || n != 10000 {
		t.Fatalf("got %d, %v", n, err)
	}
	last, err := One[client](t.Context(), db, `SELECT * FROM app.clients WHERE "order" = 9999`)
	if err != nil || last.ID == 0 || last.Visits != 10000 || last.Version != 1 || last.Shout != "C9999" {
		t.Errorf("got %+v, %v", last, err)
	}
	if _, err := clients.CopyFrom(t.Context(), db, []client{{Name: "x", Visits: 1}, {Name: "y"}}); err == nil || !strings.Contains(err.Error(), "visits") {
		t.Errorf("zero in some rows: got %v", err)
	}
}

func TestCopyFrom_HidesValues(t *testing.T) {
	type wrong struct {
		ID    any    `db:"id"`
		Email string `db:"email"`
	}
	db, log := open(t, accounts)
	table := NewTable[wrong]("accounts")
	for _, id := range []any{"hunter2", struct{ A string }{"hunter2"}, 1} {
		_, err := table.CopyFrom(t.Context(), db, []wrong{{id, "hunter2"}})
		if err == nil || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%v: got %v", id, err)
		}
		t.Log(err)
	}
	if strings.Contains(log.Text(), "hunter2") {
		t.Errorf("log: %s", log.Text())
	}
}

func TestInsert_StoredButNotRead(t *testing.T) {
	type row struct {
		Nick string `db:"nick,omitzero"`
	}
	db, _ := open(t, `CREATE TABLE nicks (nick text)`)
	err := NewTable[row]("nicks").Insert(t.Context(), db, &row{})
	if err == nil || !strings.Contains(err.Error(), "was inserted") || !strings.Contains(err.Error(), "nick") {
		t.Errorf("got %v", err)
	}
}
