package web

import (
	"context"
	stderrors "errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/juanMaAV92/go-utils/internal/logtest"
	"github.com/juanMaAV92/go-utils/logger"
)

func newLimiter(t *testing.T, limit int, window time.Duration) *MemoryLimiter {
	t.Helper()
	l, err := NewMemoryLimiter(limit, window)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestMemoryLimiter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := newLimiter(t, 3, time.Minute)
		allow := func(key string) Decision {
			d, err := l.Allow(t.Context(), key)
			if err != nil || d.Limit != 3 {
				t.Errorf("got %+v, %v", d, err)
			}
			return d
		}
		for want := 2; want >= 0; want-- {
			if d := allow("a"); !d.Allowed || d.Remaining != want {
				t.Errorf("got %+v, want %d remaining", d, want)
			}
		}
		d := allow("a")
		if d.Allowed || d.RetryAfter <= 0 || d.RetryAfter > 20*time.Second {
			t.Errorf("got %+v", d)
		}
		if !allow("b").Allowed {
			t.Error("keys are independent")
		}
		time.Sleep(d.RetryAfter)
		if !allow("a").Allowed || allow("a").Allowed {
			t.Error("after RetryAfter there is room for exactly one")
		}
		time.Sleep(time.Minute)
		if d := allow("a"); !d.Allowed || d.Remaining != 2 {
			t.Errorf("after a whole window the quota is full, got %+v", d)
		}
	})
}

func TestMemoryLimiter_Bounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := newLimiter(t, 3, time.Minute)
		for i := range 1_000_000 {
			_, _ = l.Allow(t.Context(), strconv.Itoa(i))
		}
		if n := len(l.next); n > maxLimiterKeys {
			t.Errorf("got %d keys", n)
		}
		time.Sleep(2 * time.Minute)
		_, _ = l.Allow(t.Context(), "x")
		if n := len(l.next); n != 1 {
			t.Errorf("expired keys must go, got %d", n)
		}
	})
}

func TestMemoryLimiter_Concurrent(t *testing.T) {
	l := newLimiter(t, 10, time.Hour)
	var wg sync.WaitGroup
	var allowed atomic.Int32
	for range 100 {
		wg.Go(func() {
			if d, _ := l.Allow(t.Context(), "a"); d.Allowed {
				allowed.Add(1)
			}
		})
	}
	wg.Wait()
	if allowed.Load() != 10 {
		t.Errorf("got %d", allowed.Load())
	}
}

func TestNewMemoryLimiter_Invalid(t *testing.T) {
	for _, c := range []struct {
		limit  int
		window time.Duration
	}{{0, time.Second}, {-1, time.Second}, {1, 0}, {10, time.Nanosecond}} {
		if _, err := NewMemoryLimiter(c.limit, c.window); err == nil {
			t.Errorf("%+v: expected an error", c)
		}
	}
}

func limitedMux(l Limiter, key func(*http.Request) string, log logger.Logger) *Mux {
	m := NewMux(log)
	m.Use(RateLimit(l, key, log))
	m.Handle("GET /", ok)
	return m
}

func TestRateLimit(t *testing.T) {
	m := limitedMux(newLimiter(t, 1, time.Hour), func(r *http.Request) string { return r.Header.Get("X-Client") }, nil)
	w := serve(m, "GET", "/", "", "X-Client", "a")
	if w.Code != 200 || w.Header().Get("X-RateLimit-Limit") != "1" || w.Header().Get("X-RateLimit-Remaining") != "0" {
		t.Errorf("got %d %v", w.Code, w.Header())
	}
	w = serve(m, "GET", "/", "", "X-Client", "a")
	wantError(t, w, 429, "TOO_MANY_REQUESTS")
	if s, err := strconv.Atoi(w.Header().Get("Retry-After")); err != nil || s < 3590 || s > 3600 || w.Header().Get("X-RateLimit-Limit") != "1" {
		t.Errorf("got %v", w.Header())
	}
	if serve(m, "GET", "/", "").Code != 200 || serve(m, "GET", "/", "").Code != 429 {
		t.Error("requests without a key share one quota")
	}
}

type fakeLimiter struct {
	d   Decision
	err error
}

func (f fakeLimiter) Allow(context.Context, string) (Decision, error) { return f.d, f.err }

func TestRateLimit_RetryAfterIsNeverZero(t *testing.T) {
	for wait, want := range map[time.Duration]string{0: "1", time.Millisecond: "1", 1001 * time.Millisecond: "2", 2 * time.Second: "2"} {
		m := limitedMux(fakeLimiter{d: Decision{Limit: 1, RetryAfter: wait}}, ByIP, nil)
		if got := serve(m, "GET", "/", "").Header().Get("Retry-After"); got != want {
			t.Errorf("%s: got %q, want %q", wait, got, want)
		}
	}
}

func TestRateLimit_LimiterFails(t *testing.T) {
	log := &logtest.Recorder{}
	if w := serve(limitedMux(fakeLimiter{err: stderrors.New("redis down")}, ByIP, log), "GET", "/", ""); w.Code != 200 {
		t.Errorf("got %d", w.Code)
	}
	if len(log.Entries(logger.WarningLevel)) != 1 {
		t.Errorf("got %s", log.Text())
	}
}

func TestRateLimit_SpoofedHeader(t *testing.T) {
	m := limitedMux(newLimiter(t, 2, time.Hour), ByIP, nil)
	m.Use(RealIP(nil))
	last := 0
	for i := range 3 {
		last = serve(m, "GET", "/", "", "X-Forwarded-For", "1.1.1."+strconv.Itoa(i)).Code
	}
	if last != 429 {
		t.Errorf("got %d", last)
	}
}

func TestByIP(t *testing.T) {
	for remote, want := range map[string]string{
		"1.2.3.4:5":                "1.2.3.4",
		"[2001:db8:1:2:3:4:5:6]:7": "2001:db8:1:2::/64",
		"[::ffff:1.2.3.4]:5":       "1.2.3.4",
		"":                         "",
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = remote
		if got := ByIP(r); got != want {
			t.Errorf("%s: got %q, want %q", remote, got, want)
		}
	}
}
