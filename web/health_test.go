package web

import (
	"context"
	"net/http/httptest"
	"sync/atomic"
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

func TestReady_ADeafCheckRunsOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var runs atomic.Int32
		deaf := func(context.Context) error { // ignores ctx, only the first time
			if runs.Add(1) == 1 {
				time.Sleep(time.Minute)
			}
			return nil
		}
		ready := NewServer("", NewMux(nil), nil).Ready(Check{"a", deaf})
		for i := range 5 {
			start, want := time.Now(), time.Duration(0)
			if i == 0 {
				want = checkTimeout
			}
			if w := serve(ready, "GET", "/", ""); w.Code != 503 || time.Since(start) != want {
				t.Errorf("request %d: got %d after %s, want 503 after %s", i, w.Code, time.Since(start), want)
			}
		}
		if n := runs.Load(); n != 1 {
			t.Errorf("%d runs at once, want 1", n)
		}
		time.Sleep(time.Minute)
		if w := serve(ready, "GET", "/", ""); w.Code != 200 || runs.Load() != 2 {
			t.Errorf("once it ends it must run again: got %d after %d runs", w.Code, runs.Load())
		}
	})
}

func TestReady_ACallerThatLeavesDoesNotFailTheOthers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var runs atomic.Int32
		slow := func(ctx context.Context) error {
			runs.Add(1)
			select {
			case <-time.After(time.Second):
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		ready := NewServer("", NewMux(nil), nil).Ready(Check{"a", slow})
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		defer cancel()
		first := make(chan *httptest.ResponseRecorder, 1)
		go func() { first <- serveContext(ctx, ready, "GET", "/") }()
		synctest.Wait()
		if w := serve(ready, "GET", "/", ""); w.Code != 200 || runs.Load() != 1 {
			t.Errorf("got %d after %d runs, want 200 after 1", w.Code, runs.Load())
		}
		if w := <-first; w.Code != 503 {
			t.Errorf("the one that left: got %d", w.Code)
		}
	})
}

func TestReady_APanicIsAFailure(t *testing.T) {
	ready := NewServer("", NewMux(nil), nil).Ready(Check{"a", func(context.Context) error { panic("x") }})
	for range 2 {
		if w := serve(ready, "GET", "/", ""); w.Code != 503 {
			t.Errorf("got %d", w.Code)
		}
	}
}
