package postgres

import (
	"context"
	"errors"
	"testing"
)

func heldLocks(ctx context.Context, db *DB) (int64, error) {
	return Count(ctx, db, `SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND granted
		AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`)
}

func TestLockTx(t *testing.T) {
	db, _ := open(t, "")
	locked, release := make(chan struct{}), make(chan struct{})
	first, second := make(chan error, 1), make(chan error, 1)
	go func() {
		first <- db.Tx(t.Context(), func(ctx context.Context) error {
			err := LockTx(ctx, "b", "a", "b")
			if n, countErr := heldLocks(ctx, db); countErr != nil || n != 2 {
				t.Errorf("%d locks, %v", n, countErr)
			}
			close(locked)
			<-release
			return err
		})
	}()
	<-locked
	go func() {
		second <- db.Tx(t.Context(), func(ctx context.Context) error { return LockTx(ctx, "a") })
	}()
	eventually(t, "the second waits", func() bool {
		n, _ := Count(t.Context(), db, "SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND NOT granted")
		return n == 1
	})
	close(release)
	if err := errors.Join(<-first, <-second); err != nil {
		t.Error(err)
	}
	if n, err := heldLocks(t.Context(), db); err != nil || n != 0 {
		t.Errorf("%d locks left, %v", n, err)
	}
}

func TestLockTx_AnyOrder(t *testing.T) {
	db, _ := open(t, "")
	done := make(chan error)
	for _, keys := range [][]string{{"a", "b", "c"}, {"c", "b", "a"}, {"b", "c", "a"}, {"c", "a", "b"}} {
		go func() {
			var err error
			for range 50 {
				err = errors.Join(err, db.Tx(t.Context(), func(ctx context.Context) error { return LockTx(ctx, keys...) }))
			}
			done <- err
		}()
	}
	for range 4 {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
}

func TestLockTx_OutsideTx(t *testing.T) {
	if err := LockTx(t.Context(), "a"); !errors.Is(err, ErrNoTx) {
		t.Errorf("got %v", err)
	}
	db, _ := open(t, "")
	if err := db.Tx(t.Context(), func(ctx context.Context) error { return LockTx(ctx) }); err != nil {
		t.Errorf("without keys: %v", err)
	}
}
