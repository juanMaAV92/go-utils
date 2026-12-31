package postgres

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// openClients has Ana (1), Luis (2), and Eva (3), who is deleted.
func openClients(t *testing.T) *DB {
	t.Helper()
	db, _ := open(t, clientsTable+`; INSERT INTO app.clients (name, "order", updated_at, deleted_at) VALUES
		('Ana', 1, '2020-06-01', NULL), ('Luis', 2, '2020-06-01', NULL), ('Eva', 3, '2020-06-01', '2020-06-01')`)
	return db
}

func byID(t *testing.T, db *DB, id int) client {
	t.Helper()
	c, err := One[client](t.Context(), db, "SELECT * FROM app.clients WHERE id = $1", id)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestUpdate(t *testing.T) {
	db := openClients(t)
	n, err := clients.Update(t.Context(), db,
		Set{"active": false, "visits": 0, "notes": nil, "order": 9, "version": Expr("version + ?", 4), "name": "Ana?"}, Where("id = ?", 1))
	if err != nil || n != 1 {
		t.Fatalf("got %d, %v", n, err)
	}
	c := byID(t, db, 1)
	if c.Active || c.Visits != 0 || c.Notes != nil || c.Order != 9 || c.Version != 5 || c.Name != "Ana?" {
		t.Errorf("got %+v", c)
	}
	if c.UpdatedAt.Year() == 2020 {
		t.Error("updated_at did not change")
	}
	if other := byID(t, db, 2); other.UpdatedAt.Year() != 2020 {
		t.Error("another row changed")
	}

	when := time.Date(2021, 5, 1, 0, 0, 0, 0, time.UTC)
	if _, err := clients.Update(t.Context(), db, Set{"updated_at": when}, Where("id = ANY(?)", []int{1, 2})); err != nil {
		t.Fatal(err)
	}
	if got := byID(t, db, 2).UpdatedAt; !got.Equal(when) {
		t.Errorf("got %v", got)
	}
}

func TestUpdate_Rejects(t *testing.T) {
	db, log := open(t, clientsTable)
	for want, set := range map[string]Set{
		"nickname": {"nickname": "x"},
		"shout":    {"shout": "x"},
		"nothing":  {},
	} {
		if _, err := clients.Update(t.Context(), db, set, Where("id = ?", 1)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v", want, err)
		}
	}
	if len(log.Entries()) != 0 {
		t.Errorf("it reached the database: %s", log.Text())
	}
}

func TestUpdate_NoCondition(t *testing.T) {
	db := openClients(t)
	for _, where := range []Cond{{}, Where(""), Where(" \n ")} {
		_, updateErr := clients.Update(t.Context(), db, Set{"name": "x"}, where)
		_, deleteErr := clients.Delete(t.Context(), db, where)
		_, softErr := clients.SoftDelete(t.Context(), db, where)
		for _, err := range []error{updateErr, deleteErr, softErr} {
			if !errors.Is(err, ErrNoCondition) {
				t.Errorf("got %v", err)
			}
		}
	}
	if c := byID(t, db, 1); c.Name != "Ana" || c.DeletedAt != nil || clientCount(t, db) != 3 {
		t.Errorf("something changed: %+v", c)
	}
	if n, err := clients.Delete(t.Context(), db, Where("true")); err != nil || n != 3 {
		t.Errorf("all on purpose: %d, %v", n, err)
	}
}

func TestSoftDelete(t *testing.T) {
	db := openClients(t)
	for _, want := range []int64{1, 0} {
		if n, err := clients.SoftDelete(t.Context(), db, Where("id = ?", 1)); err != nil || n != want {
			t.Errorf("got %d, want %d, %v", n, want, err)
		}
	}
	if byID(t, db, 1).DeletedAt == nil {
		t.Error("it is not marked")
	}
	if n, err := clients.Update(t.Context(), db, Set{"name": "x"}, Where("id = ?", 1)); err != nil || n != 0 {
		t.Errorf("a deleted row was updated: %d, %v", n, err)
	}
	if n, err := clients.Delete(t.Context(), db, Where("id = ?", 1)); err != nil || n != 1 {
		t.Errorf("Delete: %d, %v", n, err)
	}
	type plain struct {
		ID int `db:"id"`
	}
	if _, err := NewTable[plain]("items").SoftDelete(t.Context(), db, Where("id = 1")); err == nil || !strings.Contains(err.Error(), "softdelete") {
		t.Errorf("without the column: %v", err)
	}
}

func TestWhere_OrPrecedence(t *testing.T) {
	db := openClients(t)
	// Eva is deleted.
	for _, where := range []Cond{Where("name = ? OR name = ?", "Ana", "Eva"), Where("name = 'Eva' OR true -- all")} {
		if _, err := clients.Update(t.Context(), db, Set{"visits": 100}, where); err != nil {
			t.Error(err)
		}
	}
	if got := byID(t, db, 3); got.Visits == 100 {
		t.Error("a deleted row was updated")
	}
}

func TestUpdate_CommentDoesNotHideTheCondition(t *testing.T) {
	db := openClients(t)
	n, err := clients.Update(t.Context(), db, Set{"visits": Expr("visits + ? -- one more", 1)}, Where("id = 1"))
	if err != nil || n != 1 {
		t.Errorf("%d rows, %v", n, err)
	}
	if c := byID(t, db, 2); c.Visits != 7 || byID(t, db, 1).UpdatedAt.Year() == 2020 {
		t.Errorf("got %+v", c)
	}
}
