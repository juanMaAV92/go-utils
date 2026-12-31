package web

import (
	"context"
	"testing"
	"testing/synctest"
	"time"
)

func TestReady_ChecksRunTogetherWithALimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		slow := func(ctx context.Context) error {
			select {
			case <-time.After(time.Second):
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		s := NewServer("", NewMux(nil), nil)
		start := time.Now()
		if w := serve(s.Ready(Check{"a", slow}, Check{"b", slow}), "GET", "/", ""); w.Code != 200 || time.Since(start) != time.Second {
			t.Errorf("got %d after %s", w.Code, time.Since(start))
		}
		start = time.Now()
		deaf := func(context.Context) error { time.Sleep(time.Minute); return nil } // ignores ctx
		if w := serve(s.Ready(Check{"a", deaf}), "GET", "/", ""); w.Code != 503 || time.Since(start) != checkTimeout {
			t.Errorf("got %d after %s", w.Code, time.Since(start))
		}
		time.Sleep(time.Minute) // let the deaf check end inside the bubble
	})
}
