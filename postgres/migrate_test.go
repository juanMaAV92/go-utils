package postgres

import (
	"context"
	"embed"
	"errors"
	"maps"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed testdata/migrations/*.sql
var embedded embed.FS

func fromFiles(ctx context.Context, cfg Config) error {
	return RunMigrations(ctx, cfg, "file://testdata/migrations")
}

func fromFS(ctx context.Context, cfg Config) error {
	return RunMigrationsFS(ctx, cfg, embedded, "testdata/migrations")
}

func migrated(t *testing.T, cfg Config, version int64) *DB {
	t.Helper()
	db, err := New(t.Context(), cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close(context.Background()) })
	got, err := One[int64](t.Context(), db, "SELECT version FROM schema_migrations WHERE NOT dirty")
	if err != nil || got != version {
		t.Errorf("version %d, want %d, %v", got, version, err)
	}
	return db
}

func TestRunMigrations(t *testing.T) {
	for name, run := range map[string]func(context.Context, Config) error{"files": fromFiles, "embedded": fromFS} {
		t.Run(name, func(t *testing.T) {
			cfg := testConfig(t)
			for range 2 {
				if err := run(t.Context(), cfg); err != nil {
					t.Fatal(err)
				}
			}
			wantItems(t, migrated(t, cfg, 2), 1)
		})
	}
}

func files(more map[string]string) fstest.MapFS {
	out := fstest.MapFS{"m/001_a.up.sql": {Data: []byte("CREATE TABLE items (id int PRIMARY KEY)")}}
	for name, sql := range more {
		out["m/"+name] = &fstest.MapFile{Data: []byte(sql)}
	}
	return out
}

func TestRunMigrations_NewVersion(t *testing.T) {
	cfg := testConfig(t)
	first := files(nil)
	if err := RunMigrationsFS(t.Context(), cfg, first, "m"); err != nil {
		t.Fatal(err)
	}
	second := maps.Clone(first)
	second["m/005_b.up.sql"] = &fstest.MapFile{Data: []byte("INSERT INTO items VALUES (7)")}
	if err := RunMigrationsFS(t.Context(), cfg, second, "m"); err != nil {
		t.Fatal(err)
	}
	wantItems(t, migrated(t, cfg, 5), 7)
}

func TestRunMigrations_ExistingDatabase(t *testing.T) {
	db, _ := open(t, items+`; INSERT INTO items VALUES (9);
		CREATE TABLE schema_migrations (version bigint NOT NULL PRIMARY KEY, dirty boolean NOT NULL);
		INSERT INTO schema_migrations VALUES (1, false)`)
	if err := fromFiles(t.Context(), db.cfg); err != nil {
		t.Fatal(err)
	}
	wantItems(t, migrated(t, db.cfg, 2), 1, 9)
}

func TestRunMigrations_PasswordWithSymbols(t *testing.T) {
	db, _ := open(t, `DROP ROLE IF EXISTS "odd migrator"; CREATE ROLE "odd migrator" SUPERUSER LOGIN PASSWORD 'p@ss/w:rd #?%''\ x'`)
	t.Cleanup(func() {
		_, _ = db.pool.Exec(context.Background(), `DROP OWNED BY "odd migrator"; DROP ROLE "odd migrator"`)
	})
	cfg := db.cfg
	cfg.User, cfg.Password = "odd migrator", `p@ss/w:rd #?%'\ x`
	if err := fromFiles(t.Context(), cfg); err != nil {
		t.Error(err)
	}
	cfg.Password = "hunter2"
	if err := fromFiles(t.Context(), cfg); err == nil || strings.Contains(err.Error(), "hunter2") {
		t.Errorf("got %v", err)
	}
}

func TestRunMigrations_Failure(t *testing.T) {
	cfg := testConfig(t)
	broken := files(map[string]string{"002_b.up.sql": "INSERT INTO items VALUES (1);\nINSERT INTO nowhere VALUES (1);"})
	err := RunMigrationsFS(t.Context(), cfg, broken, "m")
	if err == nil || !strings.Contains(err.Error(), "migration 2") || !strings.Contains(err.Error(), "nowhere") {
		t.Errorf("got %v", err)
	}
	if e, ok := errors.AsType[*Error](err); !ok || e.Code != "42P01" {
		t.Errorf("got %#v", err)
	}
	err = RunMigrationsFS(t.Context(), cfg, broken, "m")
	if err == nil || !strings.Contains(err.Error(), "migration 2") || !strings.Contains(err.Error(), "dirty") {
		t.Errorf("again: got %v", err)
	}
	if err := RunMigrationsFS(t.Context(), cfg, broken, "not_there"); err == nil {
		t.Error("a folder that does not exist is not an error")
	}
}

func TestRunMigrations_Concurrent(t *testing.T) {
	cfg := testConfig(t)
	slow := files(map[string]string{"002_b.up.sql": "SELECT pg_sleep(0.2); INSERT INTO items VALUES (1)"})
	done := make(chan error)
	for range 4 {
		go func() { done <- RunMigrationsFS(t.Context(), cfg, slow, "m") }()
	}
	for range 4 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	wantItems(t, migrated(t, cfg, 2), 1)
}

func TestRunMigrations_Cancel(t *testing.T) {
	db, _ := open(t, "")
	three := files(map[string]string{
		"002_b.up.sql": "INSERT INTO items VALUES (2); SELECT pg_advisory_xact_lock(5)", "003_c.up.sql": "INSERT INTO items VALUES (3)",
	})
	waiting := func(n int64) func() bool {
		return func() bool {
			got, _ := Count(t.Context(), db, "SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND NOT granted")
			return got == n
		}
	}
	first, second := make(chan error, 1), make(chan error, 1)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err := db.Tx(t.Context(), func(tx context.Context) error {
		if _, err := Exec(tx, db, "SELECT pg_advisory_xact_lock(5)"); err != nil {
			return err
		}
		go func() { first <- RunMigrationsFS(ctx, db.cfg, three, "m") }()
		eventually(t, "the second migration waits", waiting(1))
		other, cancelOther := context.WithCancel(t.Context())
		go func() { second <- RunMigrationsFS(other, db.cfg, three, "m") }()
		eventually(t, "another process waits for its turn", waiting(2))
		cancelOther()
		if err := <-second; !errors.Is(err, context.Canceled) {
			t.Errorf("while it waits: %v", err)
		}
		cancel()
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
	wantItems(t, migrated(t, db.cfg, 2), 2) // the one that was running ended well
	if err := RunMigrationsFS(t.Context(), db.cfg, three, "m"); err != nil {
		t.Errorf("it cannot go on later: %v", err)
	}
}

func TestRunMigrations_NoLeak(t *testing.T) {
	db, _ := open(t, "")
	_ = fromFiles(t.Context(), db.cfg)
	_ = RunMigrationsFS(t.Context(), db.cfg, embedded, "not_there")
	_ = RunMigrationsFS(t.Context(), db.cfg, files(map[string]string{"009_x.up.sql": "nonsense"}), "m")
	eventually(t, "its connections close", func() bool {
		n, err := Count(t.Context(), db, "SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND pid <> pg_backend_pid()")
		return err == nil && n == 0
	})
}

func TestRunMigrations_WaitsForTheDatabase(t *testing.T) {
	cfg := testConfig(t)
	proxy(t, &cfg, 2)
	source, err := iofs.New(embedded, "testdata/migrations")
	if err != nil {
		t.Fatal(err)
	}
	if err := runMigrations(t.Context(), cfg, "files", source, []Option{quickRetry}); err != nil {
		t.Error(err)
	}
}

func TestRunMigrations_Options(t *testing.T) {
	cfg := testConfig(t)
	host := cfg.Host
	cfg.Host = "not-a-host.invalid"
	used := WithPoolConfig(func(c *pgxpool.Config) { c.ConnConfig.Host, c.ConnConfig.Fallbacks = host, nil })
	if err := RunMigrations(t.Context(), cfg, "file://testdata/migrations", used); err != nil {
		t.Error(err)
	}
	if err := RunMigrationsFS(t.Context(), cfg, embedded, "testdata/migrations", used); err != nil {
		t.Error(err)
	}
}
