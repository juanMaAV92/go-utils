package postgres

import (
	"context"
	"errors"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/juanMaAV92/go-utils/logger"
)

type calls []string

func (c *calls) after(t *testing.T, ctx context.Context, name string) {
	t.Helper()
	if err := AfterCommit(ctx, func(context.Context) { *c = append(*c, name) }); err != nil {
		t.Errorf("%s: %v", name, err)
	}
}

func TestAfterCommit(t *testing.T) {
	db, _ := open(t, items)
	for name, tt := range map[string]struct {
		fn   func(ctx context.Context, c *calls) error
		want calls
	}{
		"committed": {func(ctx context.Context, c *calls) error {
			c.after(t, ctx, "a")
			c.after(t, ctx, "b")
			if len(*c) != 0 {
				t.Error("it ran before the commit")
			}
			return nil
		}, calls{"a", "b"}},
		"error": {func(ctx context.Context, c *calls) error { c.after(t, ctx, "a"); return errBoom }, nil},
		"goexit": {func(ctx context.Context, c *calls) error {
			c.after(t, ctx, "a")
			runtime.Goexit()
			return nil
		}, nil},
		"panic": {func(ctx context.Context, c *calls) error { c.after(t, ctx, "a"); panic("boom") }, nil},
		"ignored error": {func(ctx context.Context, c *calls) error {
			c.after(t, ctx, "a")
			_, _ = Exec(ctx, db, "SELECT 1/0")
			return nil
		}, nil},
		"nested failed": {func(ctx context.Context, c *calls) error {
			c.after(t, ctx, "a")
			_ = db.Tx(ctx, func(ctx context.Context) error { c.after(t, ctx, "b"); return errBoom })
			c.after(t, ctx, "c")
			return nil
		}, calls{"a", "c"}},
		"nested": {func(ctx context.Context, c *calls) error {
			_ = db.Tx(ctx, func(ctx context.Context) error {
				return db.Tx(ctx, func(ctx context.Context) error { c.after(t, ctx, "a"); return nil })
			})
			if len(*c) != 0 {
				t.Error("it ran before the outer commit")
			}
			c.after(t, ctx, "b")
			return nil
		}, calls{"a", "b"}},
		"nested, outer failed": {func(ctx context.Context, c *calls) error {
			_ = db.Tx(ctx, func(ctx context.Context) error { c.after(t, ctx, "a"); return nil })
			return errBoom
		}, nil},
	} {
		t.Run(name, func(t *testing.T) {
			var got calls
			var wg sync.WaitGroup
			wg.Go(func() {
				defer func() { _ = recover() }()
				_ = db.Tx(t.Context(), func(ctx context.Context) error { return tt.fn(ctx, &got) })
			})
			wg.Wait()
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestAfterCommit_OutsideTx(t *testing.T) {
	db, _ := open(t, "")
	if err := AfterCommit(t.Context(), func(context.Context) {}); !errors.Is(err, ErrNoTx) {
		t.Errorf("got %v", err)
	}
	var kept context.Context
	_ = db.Tx(t.Context(), func(ctx context.Context) error { kept = ctx; return nil })
	if err := AfterCommit(kept, func(context.Context) {}); !errors.Is(err, ErrTxEnded) {
		t.Errorf("got %v", err)
	}
}

func TestAfterCommit_Context(t *testing.T) {
	db, _ := open(t, items, onePlace)
	type key struct{}
	ctx, cancel := context.WithCancel(context.WithValue(t.Context(), key{}, "kept"))
	ran := false
	err := db.Tx(ctx, func(ctx context.Context) error {
		if err := AfterCommit(ctx, func(ctx context.Context) {
			ran = true
			cancel()
			if InTx(ctx) || ctx.Err() != nil || ctx.Value(key{}) != "kept" {
				t.Errorf("in a transaction %v, %v, value %v", InTx(ctx), ctx.Err(), ctx.Value(key{}))
			}
			if n, err := Count(ctx, db, "SELECT count(*) FROM items"); err != nil || n != 1 {
				t.Errorf("%d rows, %v", n, err)
			}
		}); err != nil {
			return err
		}
		return add(ctx, db, 1)
	})
	if err != nil || !ran {
		t.Errorf("ran %v, %v", ran, err)
	}
}

func TestAfterCommit_Panic(t *testing.T) {
	db, log := open(t, "")
	var got calls
	err := db.Tx(t.Context(), func(ctx context.Context) error {
		_ = AfterCommit(ctx, func(context.Context) { panic("boom") })
		got.after(t, ctx, "next")
		return nil
	})
	if err != nil || len(got) != 1 {
		t.Errorf("got %v, %v", got, err)
	}
	if len(log.Entries(logger.ErrorLevel)) != 1 || !strings.Contains(log.Text(), "aftercommit_test.go") {
		t.Errorf("log: %s", log.Text())
	}
}

func TestAfterCommit_Retry(t *testing.T) {
	db, _ := open(t, `CREATE FUNCTION conflict() RETURNS void LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'again' USING ERRCODE = 'serialization_failure'; END $$`)
	var got calls
	attempt := 0
	err := db.Tx(t.Context(), func(ctx context.Context) error {
		attempt++
		got.after(t, ctx, strings.Repeat("x", attempt))
		if attempt < 3 {
			_, err := Exec(ctx, db, "SELECT conflict()")
			return err
		}
		return nil
	}, RetryConflicts(3))
	if err != nil || !reflect.DeepEqual(got, calls{"xxx"}) {
		t.Errorf("got %v, %v", got, err)
	}
}

func TestAfterCommit_TwoDatabases(t *testing.T) {
	a, _ := open(t, "")
	b, _ := open(t, "")
	var got calls
	err := a.Tx(t.Context(), func(ctx context.Context) error {
		got.after(t, ctx, "a")
		_ = b.Tx(ctx, func(ctx context.Context) error {
			got.after(t, ctx, "b")
			if err := LockTx(ctx, "k"); err != nil {
				t.Error(err)
			}
			for db, want := range map[*DB]int64{a: 0, b: 1} {
				if n, err := heldLocks(ctx, db); err != nil || n != want {
					t.Errorf("%d locks, want %d, %v", n, want, err)
				}
			}
			return nil
		})
		if !reflect.DeepEqual(got, calls{"b"}) {
			t.Errorf("after the inner one: %v", got)
		}
		return nil
	})
	if err != nil || !reflect.DeepEqual(got, calls{"b", "a"}) {
		t.Errorf("got %v, %v", got, err)
	}
}
