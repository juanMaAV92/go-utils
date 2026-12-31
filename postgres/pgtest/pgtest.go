// Package pgtest gives each test its own empty Postgres database.
package pgtest

import (
	"context"
	"crypto/rand"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// EnvDSN is the variable with the URL of the server. Its user must be able to create
// databases.
const EnvDSN = "TEST_POSTGRES_DSN"

// Conn says how to connect to a database.
type Conn struct {
	Host           string
	Port           int
	User, Password string
	Database       string
}

// New creates a database and removes it when the test ends, even if there are open
// connections. Without EnvDSN it skips the test, or fails it if CI is set.
func New(t testing.TB) Conn {
	t.Helper()
	dsn := os.Getenv(EnvDSN)
	if dsn == "" {
		if os.Getenv("CI") != "" {
			t.Fatalf("pgtest: %s is not set", EnvDSN)
		}
		t.Skipf("pgtest: %s is not set", EnvDSN)
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("pgtest: %s is not valid", EnvDSN)
	}
	name := "test_" + strings.ToLower(rand.Text())
	run(t, cfg, "CREATE DATABASE "+name)
	t.Cleanup(func() { run(t, cfg, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)") })
	return Conn{Host: cfg.Host, Port: int(cfg.Port), User: cfg.User, Password: cfg.Password, Database: name}
}

func run(t testing.TB, cfg *pgx.ConnConfig, sql string) {
	t.Helper()
	// Not the context of the test: it is already cancelled during the cleanup.
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("pgtest: connect: %v", err)
	}
	defer func() { _ = conn.Close(ctx) }()
	if _, err := conn.Exec(ctx, sql); err != nil {
		t.Fatalf("pgtest: %v", err)
	}
}
