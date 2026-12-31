package ratelimit

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/juanMaAV92/go-utils/internal/lostreply"
	"github.com/juanMaAV92/go-utils/redis"
	"github.com/juanMaAV92/go-utils/redis/redistest"
	"github.com/juanMaAV92/go-utils/web"
	goredis "github.com/redis/go-redis/v9"
)

func open(t *testing.T, conn redistest.Conn) *redis.Cache {
	t.Helper()
	c, err := redis.New(t.Context(), redis.Config{Host: conn.Host, Port: conn.Port, KeyPrefix: conn.KeyPrefix}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	return c
}

func limiter(t *testing.T, c *redis.Cache, name string, limit int, window time.Duration) *Limiter {
	t.Helper()
	l, err := New(c, name, limit, window)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func allow(t *testing.T, l web.Limiter, key string) web.Decision {
	t.Helper()
	d, err := l.Allow(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestLimiter_SameAsMemory(t *testing.T) {
	memory, err := web.NewMemoryLimiter(5, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	shared := limiter(t, open(t, redistest.New(t)), "api", 5, time.Hour)
	for i, key := range []string{"a", "a", "b", "a", "a", "a", "a", "a", "b", ""} {
		want, got := allow(t, memory, key), allow(t, shared, key)
		if diff := got.RetryAfter - want.RetryAfter; diff.Abs() > time.Minute {
			t.Errorf("%d: retry after %s, want %s", i, got.RetryAfter, want.RetryAfter)
		}
		got.RetryAfter = want.RetryAfter
		if got != want {
			t.Errorf("%d: got %+v, want %+v", i, got, want)
		}
	}
}

func TestLimiter_Concurrent(t *testing.T) {
	conn := redistest.New(t)
	instances := []*Limiter{
		limiter(t, open(t, conn), "api", 50, time.Hour),
		limiter(t, open(t, conn), "api", 50, time.Hour),
	}
	var allowed atomic.Int32
	var wg sync.WaitGroup
	for i := range 200 {
		wg.Go(func() {
			d, err := instances[i%2].Allow(t.Context(), "a")
			if err != nil {
				t.Error(err)
			}
			if d.Allowed {
				allowed.Add(1)
			}
		})
	}
	wg.Wait()
	if allowed.Load() != 50 {
		t.Errorf("%d were allowed", allowed.Load())
	}
}

func TestLimiter_Recovers(t *testing.T) {
	c := open(t, redistest.New(t))
	l := limiter(t, c, "api", 4, time.Hour) // one every 15 minutes
	for range 4 {
		allow(t, l, "a")
	}
	d := allow(t, l, "a")
	if d.Allowed || d.RetryAfter > 15*time.Minute || d.RetryAfter < 14*time.Minute {
		t.Fatalf("got %+v", d)
	}
	// As if half an hour had gone by.
	if err := c.Client().DecrBy(t.Context(), l.key("a"), (30 * time.Minute).Microseconds()).Err(); err != nil {
		t.Fatal(err)
	}
	if d := allow(t, l, "a"); !d.Allowed || d.Remaining != 1 {
		t.Errorf("got %+v", d)
	}
	allow(t, l, "a")
	if d := allow(t, l, "a"); d.Allowed {
		t.Errorf("only two came back: %+v", d)
	}
}

func TestLimiter_Keys(t *testing.T) {
	c := open(t, redistest.New(t))
	allow(t, limiter(t, c, "one", 1, time.Hour), "hunter2")
	if d := allow(t, limiter(t, c, "two", 1, time.Hour), "hunter2"); !d.Allowed {
		t.Error("limits with another name must not share the quota")
	}
	keys := c.Client().Keys(t.Context(), c.Key("*")).Val()
	if len(keys) != 2 {
		t.Fatalf("got %v", keys)
	}
	for _, k := range keys {
		if ttl := c.Client().PTTL(t.Context(), k).Val(); strings.Contains(k, "hunter2") || ttl <= 0 || ttl > time.Hour+time.Second {
			t.Errorf("%s has a TTL of %s", k, ttl)
		}
	}
}

func TestNew_Invalid(t *testing.T) {
	c := open(t, redistest.New(t))
	for _, tc := range []struct {
		name   string
		limit  int
		window time.Duration
	}{{"a", 0, time.Hour}, {"a", -1, time.Hour}, {"a", 1, 0}, {"a", 2, time.Microsecond}, {"", 1, time.Hour}} {
		if _, err := New(c, tc.name, tc.limit, tc.window); err == nil {
			t.Errorf("%+v: want an error", tc)
		}
	}
}

func TestLimiter_WithWeb(t *testing.T) {
	c := open(t, redistest.New(t))
	h := web.RateLimit(limiter(t, c, "api", 1, time.Hour), web.ByIP, nil)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	call := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
		return w
	}
	if w := call(); w.Code != 200 {
		t.Errorf("got %d", w.Code)
	}
	if w := call(); w.Code != 429 || w.Header().Get("Retry-After") == "" {
		t.Errorf("got %d, %v", w.Code, w.Header())
	}
	_ = c.Close(t.Context())
	if w := call(); w.Code != 200 {
		t.Errorf("without Redis the request goes through: got %d", w.Code)
	}
}

func TestLimiter_LostReply(t *testing.T) {
	conn := redistest.New(t)
	direct := open(t, conn)
	if err := take.Load(t.Context(), direct.Client()).Err(); err != nil {
		t.Fatal(err)
	}
	d := &lostreply.Dialer{Addr: conn.Addr(), Word: "evalsha"}
	c, err := redis.New(t.Context(), redis.Config{Host: conn.Host, Port: conn.Port, KeyPrefix: conn.KeyPrefix}, nil,
		redis.WithClientOptions(func(o *goredis.Options) { o.Dialer = d.Dial }))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close(t.Context()) }()
	d.Arm()
	if _, err := limiter(t, c, "api", 5, time.Hour).Allow(t.Context(), "a"); !errors.Is(err, redis.ErrMaybeApplied) || d.Armed() {
		t.Errorf("got %v", err)
	}
	if got := allow(t, limiter(t, direct, "api", 5, time.Hour), "a"); got.Remaining != 3 {
		t.Errorf("the lost one must count once: %+v", got)
	}
}
