package pgtest

import (
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5"
)

func connect(t *testing.T, c Conn) *pgx.Conn {
	t.Helper()
	conn, err := pgx.Connect(t.Context(), fmt.Sprintf("host=%s port=%d user=%s password=%s dbname=%s sslmode=disable",
		c.Host, c.Port, c.User, c.Password, c.Database))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close(t.Context()) })
	return conn
}

func TestNew_Isolated(t *testing.T) {
	a, b := New(t), New(t)
	if a.Database == b.Database {
		t.Fatal("same database")
	}
	if _, err := connect(t, a).Exec(t.Context(), "CREATE TABLE only_here ()"); err != nil {
		t.Fatal(err)
	}
	var found bool
	err := connect(t, b).QueryRow(t.Context(), "SELECT to_regclass('only_here') IS NOT NULL").Scan(&found)
	if err != nil || found {
		t.Errorf("found %v, %v", found, err)
	}
}

func TestNew_DropsTheDatabase(t *testing.T) {
	var used string
	t.Run("inner", func(t *testing.T) {
		c := New(t)
		used = c.Database
		connect(t, c) // still open when New cleans up
	})
	var n int
	err := connect(t, New(t)).QueryRow(t.Context(), "SELECT count(*) FROM pg_database WHERE datname = $1", used).Scan(&n)
	if err != nil || n != 0 {
		t.Errorf("%d left, %v", n, err)
	}
}
