package postgres

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
)

const items = `CREATE TABLE items (id int PRIMARY KEY)`

var errBoom = errors.New("boom")

func add(ctx context.Context, db *DB, id int) error {
	_, err := Exec(ctx, db, "INSERT INTO items VALUES ($1)", id)
	return err
}

func wantItems(t *testing.T, db *DB, want ...int) {
	t.Helper()
	got, err := Many[int](t.Context(), db, "SELECT id FROM items ORDER BY id")
	if err != nil || len(got) != len(want) {
		t.Errorf("items %v, want %v, %v", got, want, err)
		return
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("items %v, want %v", got, want)
		}
	}
}

func TestTx_Commit(t *testing.T) {
	db, _ := open(t, items, onePlace)
	if InTx(t.Context()) {
		t.Error("in a transaction before it starts")
	}
	err := db.Tx(t.Context(), func(ctx context.Context) error {
		if !InTx(ctx) {
			t.Error("not in a transaction")
		}
		return add(ctx, db, 1)
	})
	if err != nil {
		t.Fatal(err)
	}
	wantItems(t, db, 1)
}

func TestTx_Rollback(t *testing.T) {
	for name, tt := range map[string]struct {
		end  func(cancel func()) error
		want error
	}{
		"error":     {func(func()) error { return errBoom }, errBoom},
		"cancelled": {func(cancel func()) error { cancel(); return nil }, context.Canceled},
		"panic":     {func(func()) error { panic("boom") }, nil},
		"goexit":    {func(func()) error { runtime.Goexit(); return nil }, nil},
	} {
		t.Run(name, func(t *testing.T) {
			db, _ := open(t, items, onePlace)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var err error
			var recovered any
			var wg sync.WaitGroup
			wg.Go(func() {
				defer func() { recovered = recover() }()
				err = db.Tx(ctx, func(ctx context.Context) error {
					if err := add(ctx, db, 1); err != nil {
						t.Error(err)
					}
					return tt.end(cancel)
				})
			})
			wg.Wait()
			if !errors.Is(err, tt.want) {
				t.Errorf("got %v", err)
			}
			if (recovered != nil) != (name == "panic") {
				t.Errorf("recovered %v", recovered)
			}
			wantItems(t, db) // with a single connection, so it also came back
		})
	}
}

type userStore struct{ db *DB }

func (s userStore) Create(ctx context.Context, id int) error { return add(ctx, s.db, id) }

type roleStore struct{ db *DB }

func (s roleStore) Assign(ctx context.Context, id int) error {
	_, err := Exec(ctx, s.db, "INSERT INTO roles VALUES ($1)", id)
	return err
}

func TestTx_AcrossRepositories(t *testing.T) {
	db, _ := open(t, items+`; CREATE TABLE roles (id int CHECK (id < 10))`)
	users, roles := userStore{db}, roleStore{db}
	// All a service needs, so that its tests can use a double.
	var transactions interface {
		Tx(ctx context.Context, fn func(ctx context.Context) error, opts ...TxOption) error
	} = db
	register := func(id int) error {
		return transactions.Tx(t.Context(), func(ctx context.Context) error {
			if err := users.Create(ctx, id); err != nil {
				return err
			}
			return roles.Assign(ctx, id)
		})
	}
	if err := register(1); err != nil {
		t.Fatal(err)
	}
	if err := register(11); !errors.Is(err, ErrConstraintViolation) {
		t.Errorf("got %v", err)
	}
	wantItems(t, db, 1)
}

func TestTx_IgnoredError(t *testing.T) {
	db, _ := open(t, items)
	fail := func(ctx context.Context) error {
		_ = add(ctx, db, 1)
		_ = add(ctx, db, 1) // duplicate, and nobody looks
		return nil
	}
	if err := db.Tx(t.Context(), fail); !errors.Is(err, ErrDuplicateRecord) || !strings.Contains(err.Error(), "ignored") {
		t.Errorf("got %v", err)
	}
	wantItems(t, db)

	err := db.Tx(t.Context(), func(ctx context.Context) error {
		if err := db.Tx(ctx, fail); !errors.Is(err, ErrDuplicateRecord) {
			t.Errorf("nested: got %v", err)
		}
		return add(ctx, db, 2)
	})
	if err != nil {
		t.Errorf("the outer one could not go on: %v", err)
	}
	wantItems(t, db, 2)
}

func TestTx_Nested(t *testing.T) {
	db, _ := open(t, items, onePlace)
	nested := func(outer, inner error) error {
		return db.Tx(t.Context(), func(ctx context.Context) error {
			if err := add(ctx, db, 1); err != nil {
				return err
			}
			err := db.Tx(ctx, func(ctx context.Context) error {
				if err := add(ctx, db, 2); err != nil {
					return err
				}
				return inner
			})
			if !errors.Is(err, inner) {
				t.Errorf("inner: got %v", err)
			}
			return outer
		})
	}
	if err := nested(errBoom, nil); !errors.Is(err, errBoom) {
		t.Errorf("got %v", err)
	}
	wantItems(t, db)
	if err := nested(nil, errBoom); err != nil {
		t.Errorf("got %v", err)
	}
	wantItems(t, db, 1)
}

func TestTx_NestedPanic(t *testing.T) {
	db, _ := open(t, items, onePlace)
	err := db.Tx(t.Context(), func(ctx context.Context) error {
		func() {
			defer func() { _ = recover() }()
			_ = db.Tx(ctx, func(ctx context.Context) error {
				_ = add(ctx, db, 1)
				panic("boom")
			})
		}()
		return add(ctx, db, 2)
	})
	if err != nil {
		t.Error(err)
	}
	wantItems(t, db, 2)
}

func TestTx_NestedOptions(t *testing.T) {
	db, _ := open(t, "")
	err := db.Tx(t.Context(), func(ctx context.Context) error {
		return db.Tx(ctx, func(context.Context) error { t.Error("it ran"); return nil }, ReadOnly())
	})
	if err == nil || !strings.Contains(err.Error(), "options") {
		t.Errorf("got %v", err)
	}
}

func TestTx_Options(t *testing.T) {
	db, _ := open(t, "")
	err := db.Tx(t.Context(), func(ctx context.Context) error {
		checkIn := func(name, want string) {
			if got, err := One[string](ctx, db, "SELECT current_setting($1)", name); err != nil || got != want {
				t.Errorf("%s = %q, %v", name, got, err)
			}
		}
		checkIn("transaction_isolation", "repeatable read")
		checkIn("transaction_read_only", "on")
		return nil
	}, Isolation(pgx.RepeatableRead), ReadOnly())
	if err != nil {
		t.Error(err)
	}
}

func TestTx_OutsideContext(t *testing.T) {
	db, _ := open(t, items, onePlace)
	err := db.Tx(t.Context(), func(context.Context) error { return add(t.Context(), db, 1) })
	if !errors.Is(err, ErrBusy) {
		t.Errorf("got %v", err)
	}
}

func TestTx_AfterEnd(t *testing.T) {
	db, _ := open(t, items)
	var kept, keptInner context.Context
	err := db.Tx(t.Context(), func(ctx context.Context) error {
		kept = ctx
		_ = db.Tx(ctx, func(ctx context.Context) error { keptInner = ctx; return nil })
		if err := add(keptInner, db, 1); !errors.Is(err, ErrTxEnded) {
			t.Errorf("inner: got %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := add(kept, db, 1); !errors.Is(err, ErrTxEnded) {
		t.Errorf("got %v", err)
	}
	if err := db.Tx(kept, func(context.Context) error { return nil }); !errors.Is(err, ErrTxEnded) {
		t.Errorf("nested: got %v", err)
	}
	if InTx(kept) {
		t.Error("still in a transaction")
	}
	wantItems(t, db)
}

func TestTx_RetryConflicts(t *testing.T) {
	// Each transaction reads all the rows and adds one: serializable only lets one win
	// if they overlap.
	run := func(db *DB, opts ...TxOption) (failed int, attempts int32) {
		var ready, done sync.WaitGroup
		ready.Add(2)
		var calls, failures atomic.Int32
		for i := range 2 {
			done.Go(func() {
				first := true
				err := db.Tx(t.Context(), func(ctx context.Context) error {
					calls.Add(1)
					n, err := Count(ctx, db, "SELECT count(*) FROM items")
					if first {
						first = false
						ready.Done()
						ready.Wait()
					}
					if err != nil {
						return err
					}
					return add(ctx, db, int(n)*10+i)
				}, append(opts, Isolation(pgx.Serializable))...)
				if err != nil {
					failures.Add(1)
					if e, ok := errors.AsType[*Error](err); !ok || e.Code != "40001" {
						t.Errorf("got %v", err)
					}
				}
			})
		}
		done.Wait()
		return int(failures.Load()), calls.Load()
	}
	db, _ := open(t, items)
	if failed, calls := run(db); failed != 1 || calls != 2 {
		t.Errorf("without the option: %d failed, %d calls", failed, calls)
	}
	db, _ = open(t, items)
	// While the COMMIT of the winner is being written to disk the other one still
	// conflicts with it, so how many attempts it takes depends on the disk.
	if failed, calls := run(db, RetryConflicts(20)); failed != 0 || calls < 3 {
		t.Errorf("with the option: %d failed, %d calls", failed, calls)
	}
	if n, err := Count(t.Context(), db, "SELECT count(*) FROM items"); err != nil || n != 2 {
		t.Errorf("%d rows, %v", n, err)
	}
}

func TestTx_RetryOnlyConflicts(t *testing.T) {
	db, _ := open(t, items)
	calls := 0
	err := db.Tx(t.Context(), func(context.Context) error { calls++; return errBoom }, RetryConflicts(5))
	if !errors.Is(err, errBoom) || calls != 1 {
		t.Errorf("%d calls, %v", calls, err)
	}
}

func TestTx_TwoDatabases(t *testing.T) {
	a, _ := open(t, items, onePlace)
	b, _ := open(t, items, onePlace)
	err := a.Tx(t.Context(), func(ctx context.Context) error {
		_ = add(ctx, a, 1)
		_ = add(ctx, b, 2) // not part of the transaction
		_ = b.Tx(ctx, func(ctx context.Context) error {
			_ = add(ctx, a, 3)
			_ = add(ctx, b, 4)
			return nil
		})
		return errBoom
	})
	if !errors.Is(err, errBoom) {
		t.Errorf("got %v", err)
	}
	wantItems(t, a)
	wantItems(t, b, 2, 4)
}

func TestTx_CancelDuringQuery(t *testing.T) {
	db, _ := open(t, items, func(c *Config) { c.MaxPoolSize = 2 })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	failed := make(chan error, 1)
	go func() {
		failed <- db.Tx(ctx, func(ctx context.Context) error {
			if err := add(ctx, db, 1); err != nil {
				return err
			}
			_, err := Exec(ctx, db, "SELECT pg_sleep(60)")
			return err
		})
	}()
	eventually(t, "it sleeps", func() bool {
		n, _ := Count(t.Context(), db, "SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND state = 'active' AND query = 'SELECT pg_sleep(60)'")
		return n == 1
	})
	cancel()
	if err := <-failed; !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
	wantItems(t, db)
}

func TestTx_BusyConnection(t *testing.T) {
	db, _ := open(t, items)
	err := db.Tx(t.Context(), func(ctx context.Context) error {
		rows, err := ctx.Value(txKey{db}).(*txState).tx.Query(ctx, "SELECT 1")
		if err != nil {
			return err
		}
		defer rows.Close() // as another goroutine would have it open
		return add(ctx, db, 1)
	})
	if err == nil || !strings.Contains(err.Error(), "goroutines") {
		t.Errorf("got %v", err)
	}
}

func TestTx_IgnoredErrorIsTheOneThatMattered(t *testing.T) {
	db, _ := open(t, items)
	err := db.Tx(t.Context(), func(ctx context.Context) error {
		if _, err := One[int](ctx, db, "SELECT id FROM items"); !errors.Is(err, ErrNotFound) {
			t.Errorf("got %v", err)
		}
		_ = add(ctx, db, 1)
		_ = add(ctx, db, 1)
		_ = add(ctx, db, 2) // rejected because of the previous one
		return nil
	})
	if !errors.Is(err, ErrDuplicateRecord) || errors.Is(err, ErrNotFound) {
		t.Errorf("got %v", err)
	}
}
