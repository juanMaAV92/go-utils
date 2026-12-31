package postgres

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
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
