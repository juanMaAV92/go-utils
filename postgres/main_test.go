package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/juanMaAV92/go-utils/internal/logtest"
	"github.com/juanMaAV92/go-utils/postgres/pgtest"
)

func testConfig(t testing.TB) Config {
	t.Helper()
	c := pgtest.New(t)
	return Config{Host: c.Host, Port: c.Port, User: c.User, Password: c.Password, Name: c.Database, SSLMode: "disable"}
}

// open returns a DB on its own database, after running setup in it.
func open(t testing.TB, setup string, change ...func(*Config)) (*DB, *logtest.Recorder) {
	t.Helper()
	cfg := testConfig(t)
	for _, fn := range change {
		fn(&cfg)
	}
	log := &logtest.Recorder{}
	db, err := New(t.Context(), cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close(context.Background()) })
	if setup != "" {
		if _, err := db.pool.Exec(t.Context(), setup); err != nil {
			t.Fatal(err)
		}
	}
	return db, log
}

// onePlace gives a pool with a single connection that does not wait long for it.
func onePlace(c *Config) { c.MaxPoolSize, c.AcquireTimeout = 1, 50*time.Millisecond }

// eventually waits until ok. The limit is only there so that a bug does not hang.
func eventually(t testing.TB, what string, ok func() bool) {
	t.Helper()
	for limit := time.Now().Add(20 * time.Second); time.Now().Before(limit); {
		if ok() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("never happened: %s", what)
}
