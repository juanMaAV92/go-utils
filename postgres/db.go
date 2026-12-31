// Package postgres runs explicit SQL on Postgres, with typed results, transactions
// across repositories and errors that never show the values of a query.
package postgres

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	apierrors "github.com/juanMaAV92/go-utils/errors"
	"github.com/juanMaAV92/go-utils/logger"
	"github.com/juanMaAV92/go-utils/retry"
)

// ErrBusy means that there was no connection within Config.AcquireTimeout: all of them
// were in use, or the server did not answer to a new one. The web
// package answers it with a 503.
var ErrBusy = fmt.Errorf("postgres: no connection available in time: %w", apierrors.ErrServiceUnavailable())

// DB is a pool of connections. It is safe for concurrent use.
type DB struct {
	pool *pgxpool.Pool
	cfg  Config
	log  logger.Logger
}

type options struct {
	pool       []func(*pgxpool.Config)
	retryDelay time.Duration
}

// Option configures New.
type Option func(*options)

// WithPoolConfig changes what Config does not cover, such as a TLS certificate or a
// type of its own. It runs last.
func WithPoolConfig(fn func(*pgxpool.Config)) Option {
	return func(o *options) { o.pool = append(o.pool, fn) }
}

// New connects and checks that the database answers. It tries three times, but only
// once if the credentials or the name of the database are wrong. log is optional.
func New(ctx context.Context, cfg Config, log logger.Logger, opts ...Option) (*DB, error) {
	o := options{retryDelay: time.Second}
	for _, opt := range opts {
		opt(&o)
	}
	cfg = cfg.withDefaults()
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	poolConfig, err := cfg.pool()
	if err != nil {
		return nil, err
	}
	poolConfig.ConnConfig.Tracer = newTracer(cfg, log)
	for _, fn := range o.pool {
		fn(poolConfig)
	}
	pool, err := pgxpool.NewWithConfig(ctx, poolConfig)
	if err != nil {
		return nil, fmt.Errorf("postgres: %w", err)
	}
	if err := connect(ctx, o.retryDelay, pool.Ping); err != nil {
		pool.Close()
		return nil, err
	}
	return &DB{pool: pool, cfg: cfg, log: log}, nil
}

func connect(ctx context.Context, retryDelay time.Duration, fn func(ctx context.Context) error) error {
	policy := retry.Policy{Attempts: 3, BaseDelay: retryDelay, Retryable: canReconnect}
	_, err := retry.Do(ctx, policy, func(ctx context.Context) (struct{}, error) { return struct{}{}, fn(ctx) })
	if err != nil {
		return fmt.Errorf("postgres: connect: %w", err)
	}
	return nil
}

// pool sets the password apart, so that no error of the parser can quote it.
func (c Config) pool() (*pgxpool.Config, error) {
	quote := strings.NewReplacer(`\`, `\\`, `'`, `\'`)
	cfg, err := pgxpool.ParseConfig(fmt.Sprintf("host='%s' port=%d user='%s' dbname='%s' sslmode=%s",
		quote.Replace(c.Host), c.Port, quote.Replace(c.User), quote.Replace(c.Name), c.SSLMode))
	if err != nil {
		return nil, fmt.Errorf("postgres: %w", err)
	}
	cfg.ConnConfig.Password = c.Password
	cfg.ConnConfig.ConnectTimeout = c.ConnectTimeout
	cfg.MaxConns = int32(c.MaxPoolSize)
	cfg.MinConns = int32(c.MinConns)
	cfg.MaxConnLifetime = c.MaxLifeTime
	cfg.MaxConnLifetimeJitter = c.MaxLifeTime / 10 // so they are not all renewed at once
	cfg.MaxConnIdleTime = c.MaxIdleTime
	return cfg, nil
}

func canReconnect(err error) bool {
	pgErr, ok := errors.AsType[*pgconn.PgError](err)
	return !ok || !strings.HasPrefix(pgErr.Code, "28") && pgErr.Code != "3D000"
}

// Pool gives direct access to pgx, for what this package does not cover. It knows
// nothing of the transaction in a context.
func (db *DB) Pool() *pgxpool.Pool { return db.pool }

// Ping checks that the database answers. It fits in web.Check.
func (db *DB) Ping(ctx context.Context) error {
	conn, err := db.acquire(ctx)
	if err != nil {
		return translate(ctx, "", err)
	}
	defer conn.Release()
	return translate(ctx, "", conn.Ping(ctx))
}

// Close waits for the connections in use and closes the pool. If ctx ends first it
// returns its error and the pool closes later, on its own.
func (db *DB) Close(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		db.pool.Close()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("postgres: close with connections in use: %w", ctx.Err())
	}
}

// acquire waits for a free connection up to AcquireTimeout.
func (db *DB) acquire(ctx context.Context) (*pgxpool.Conn, error) {
	waiting, cancel := context.WithTimeout(ctx, db.cfg.AcquireTimeout)
	defer cancel()
	conn, err := db.pool.Acquire(waiting)
	switch {
	case err == nil:
		return conn, nil
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case waiting.Err() != nil:
		return nil, ErrBusy
	}
	return nil, err
}
