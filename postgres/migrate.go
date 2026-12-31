package postgres

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"time"

	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/database"
	migratepgx "github.com/golang-migrate/migrate/v4/database/pgx/v5"
	"github.com/golang-migrate/migrate/v4/source"
	_ "github.com/golang-migrate/migrate/v4/source/file" // for file://
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
)

// migrationsLock is an advisory lock, of each database, for one process to migrate at a
// time. golang-migrate has its own, but it gives up after 15 seconds.
const migrationsLock = 7_302_118_224_451

// RunMigrations applies the migrations of a folder that are still missing, such as
// "file:///app/migrations". Their files are named 001_users.up.sql, as golang-migrate
// wants them, and the version is kept in the table schema_migrations.
//
// Several processes can call it at once: one migrates and the others wait. If ctx is
// cancelled, it ends the migration that is running and stops there.
//
// Of the options, only the ConnConfig matters here, such as a certificate.
//
// A migration that fails leaves its version marked as dirty, and nothing else runs until
// someone checks the database and corrects that row.
func RunMigrations(ctx context.Context, cfg Config, folder string, opts ...Option) error {
	files, err := source.Open(folder)
	if err != nil {
		return fmt.Errorf("postgres: migrations: %w", err)
	}
	return runMigrations(ctx, cfg, folder, files, opts)
}

// RunMigrationsFS is RunMigrations for a folder of fsys, such as an embed.FS.
func RunMigrationsFS(ctx context.Context, cfg Config, fsys fs.FS, folder string, opts ...Option) error {
	files, err := iofs.New(fsys, folder)
	if err != nil {
		return fmt.Errorf("postgres: migrations: %w", err)
	}
	return runMigrations(ctx, cfg, folder, files, opts)
}

func runMigrations(ctx context.Context, cfg Config, folder string, files source.Driver, opts []Option) (err error) {
	defer func() { _ = files.Close() }()
	cfg = cfg.withDefaults()
	if err := cfg.validate(); err != nil {
		return err
	}
	poolConfig, err := cfg.pool()
	if err != nil {
		return err
	}
	o := options{retryDelay: time.Second}
	for _, opt := range opts {
		opt(&o)
	}
	for _, fn := range o.pool {
		fn(poolConfig)
	}
	var turn *pgx.Conn
	err = connect(ctx, o.retryDelay, func(ctx context.Context) (err error) {
		turn, err = pgx.ConnectConfig(ctx, poolConfig.ConnConfig)
		return err
	})
	if err != nil {
		return err
	}
	defer func() { // which also frees the lock
		end, cancel := context.WithTimeout(context.WithoutCancel(ctx), endTimeout)
		defer cancel()
		_ = turn.Close(end)
	}()
	if _, err := turn.Exec(ctx, "SELECT pg_advisory_lock($1)", int64(migrationsLock)); err != nil {
		return fmt.Errorf("wait to migrate: %w", translate(ctx, "", err))
	}

	db := stdlib.OpenDB(*poolConfig.ConnConfig)
	defer func() { _ = db.Close() }()
	target, err := migratepgx.WithInstance(db, &migratepgx.Config{})
	if err != nil {
		return migrationError(ctx, nil, err)
	}
	defer func() { _ = target.Close() }()
	m, err := migrate.NewWithInstance(folder, files, cfg.Name, target)
	if err != nil {
		return migrationError(ctx, nil, err)
	}
	stop := context.AfterFunc(ctx, func() { m.GracefulStop <- true })
	defer stop()
	if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return migrationError(ctx, m, err)
	}
	if ctx.Err() != nil {
		return fmt.Errorf("postgres: migrations: %w", ctx.Err())
	}
	return nil
}

// migrationError says which migration failed and where, without repeating its SQL.
func migrationError(ctx context.Context, m *migrate.Migrate, err error) error {
	if dirty, ok := errors.AsType[migrate.ErrDirty](err); ok {
		return fmt.Errorf("postgres: migration %d failed before and is marked as dirty: check the database and correct its row in schema_migrations: %w", dirty.Version, err)
	}
	failure, ok := errors.AsType[database.Error](err)
	if !ok {
		if pointer, isPointer := errors.AsType[*database.Error](err); isPointer {
			failure, ok = *pointer, true
		}
	}
	if !ok {
		return fmt.Errorf("postgres: migrations: %w", err)
	}
	cause := failure.OrigErr
	if _, answered := errors.AsType[*pgconn.PgError](cause); answered {
		cause = translate(context.WithoutCancel(ctx), string(failure.Query), cause)
	}
	if m != nil {
		if version, dirty, versionErr := m.Version(); versionErr == nil && dirty {
			return fmt.Errorf("migration %d, line %d: %w", version, failure.Line, cause)
		}
	}
	return fmt.Errorf("migrations: %w", cause)
}
