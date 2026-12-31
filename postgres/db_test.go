package postgres

import (
	"context"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestNew_PasswordWithSymbols(t *testing.T) {
	const password = `p@ss/w:rd #?%'\ x`
	db, _ := open(t, `DROP ROLE IF EXISTS "odd user"; CREATE ROLE "odd user" LOGIN PASSWORD 'p@ss/w:rd #?%''\ x'`)
	t.Cleanup(func() { _, _ = db.pool.Exec(context.Background(), `DROP ROLE "odd user"`) })

	cfg := db.cfg
	cfg.User, cfg.Password = "odd user", password
	other, err := New(t.Context(), cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = other.Close(t.Context())
}

// proxy forwards to the test server, but cuts the first connections.
func proxy(t *testing.T, cfg *Config, cut int32) *atomic.Int32 {
	t.Helper()
	target := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	var seen atomic.Int32
	go func() {
		for {
			in, err := l.Accept()
			if err != nil {
				return
			}
			if seen.Add(1) <= cut {
				_ = in.Close()
				continue
			}
			out, err := net.Dial("tcp", target)
			if err != nil {
				_ = in.Close()
				continue
			}
			go func() { _, _ = io.Copy(out, in); _ = out.Close() }()
			go func() { _, _ = io.Copy(in, out); _ = in.Close() }()
		}
	}()
	addr := l.Addr().(*net.TCPAddr)
	cfg.Host, cfg.Port = "127.0.0.1", addr.Port
	return &seen
}

func quickRetry(o *options) { o.retryDelay = time.Millisecond }

func TestNew_Retry(t *testing.T) {
	cfg := testConfig(t)
	seen := proxy(t, &cfg, 2)
	db, err := New(t.Context(), cfg, nil, quickRetry)
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Close(t.Context())
	if seen.Load() != 3 {
		t.Errorf("%d connections", seen.Load())
	}
}

func TestNew_NoRetryOnBadCredentials(t *testing.T) {
	for name, change := range map[string]func(*Config){
		"password": func(c *Config) { c.Password = "hunter2" },
		"database": func(c *Config) { c.Name = "not_there" },
	} {
		t.Run(name, func(t *testing.T) {
			cfg := testConfig(t)
			change(&cfg)
			seen := proxy(t, &cfg, 0)
			_, err := New(t.Context(), cfg, nil, quickRetry)
			if err == nil || strings.Contains(err.Error(), "hunter2") {
				t.Errorf("got %v", err)
			}
			if seen.Load() != 1 {
				t.Errorf("%d connections", seen.Load())
			}
		})
	}
}

func TestNew_InvalidConfig(t *testing.T) {
	for want, change := range map[string]func(*Config){
		"SSLMode":     func(c *Config) { c.SSLMode = "sometimes" },
		"Host":        func(c *Config) { c.Host = "" },
		"MaxPoolSize": func(c *Config) { c.MaxPoolSize = -1 },
		"MinConns":    func(c *Config) { c.MinConns = 11 },
	} {
		cfg := Config{Host: "h", User: "u", Name: "n"}
		change(&cfg)
		if _, err := New(t.Context(), cfg, nil); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: got %v", want, err)
		}
	}
}

func TestNew_IgnoresThePGVariables(t *testing.T) {
	cfg := testConfig(t)
	t.Setenv("PGDATABASE", "other")
	t.Setenv("PGPASSWORD", "other")
	t.Setenv("PGHOST", "other")
	db, err := New(t.Context(), cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Close(t.Context())
}

func TestNew_PoolConfig(t *testing.T) {
	db, err := New(t.Context(), testConfig(t), nil, WithPoolConfig(func(c *pgxpool.Config) {
		c.ConnConfig.RuntimeParams["application_name"] = "orders"
	}))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close(t.Context()) }()
	var got string
	if err := db.Pool().QueryRow(t.Context(), "SHOW application_name").Scan(&got); err != nil || got != "orders" {
		t.Errorf("got %q, %v", got, err)
	}
}

func TestPing(t *testing.T) {
	db, _ := open(t, "", onePlace)
	if err := db.Ping(t.Context()); err != nil {
		t.Fatal(err)
	}
	conn, err := db.pool.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Ping(t.Context()); !errors.Is(err, ErrBusy) {
		t.Errorf("got %v", err)
	}
	conn.Release()
}

func TestClose_WaitsForQueries(t *testing.T) {
	db, _ := open(t, "")
	conn, err := db.pool.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if err := db.Close(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("with a connection in use: %v", err)
	}
	closed := make(chan error, 1)
	go func() { closed <- db.Close(t.Context()) }()
	conn.Release()
	if err := <-closed; err != nil {
		t.Errorf("got %v", err)
	}
}
