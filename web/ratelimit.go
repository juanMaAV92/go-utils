package web

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/juanMaAV92/go-utils/errors"
	"github.com/juanMaAV92/go-utils/logger"
)

// Decision is the answer of a Limiter.
type Decision struct {
	Allowed    bool
	Limit      int
	Remaining  int
	RetryAfter time.Duration // when it is not allowed
}

// Limiter counts the requests of each key.
type Limiter interface {
	Allow(ctx context.Context, key string) (Decision, error)
}

// maxLimiterKeys bounds the memory of a MemoryLimiter.
const maxLimiterKeys = 100_000

// MemoryLimiter is a Limiter for one process. With several instances each one
// counts on its own.
type MemoryLimiter struct {
	limit    int
	window   time.Duration
	interval time.Duration // between requests at a steady pace

	mu    sync.Mutex
	next  map[string]time.Time // GCRA: when the quota of each key is full again
	sweep time.Time            // next cleanup
}

// NewMemoryLimiter allows limit requests per window for each key. The quota comes
// back little by little, not all at once at the end of the window.
func NewMemoryLimiter(limit int, window time.Duration) (*MemoryLimiter, error) {
	if limit <= 0 || window/time.Duration(max(limit, 1)) <= 0 {
		return nil, fmt.Errorf("web: %d requests per %s is not a valid limit", limit, window)
	}
	return &MemoryLimiter{limit: limit, window: window, interval: window / time.Duration(limit), next: map[string]time.Time{}}, nil
}

// Allow never returns an error.
func (l *MemoryLimiter) Allow(_ context.Context, key string) (Decision, error) {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	if now.After(l.sweep) {
		for k, full := range l.next {
			if !full.After(now) {
				delete(l.next, k)
			}
		}
		l.sweep = now.Add(l.window)
	}

	full, known := l.next[key]
	if full.Before(now) {
		full = now
	}
	used := full.Add(l.interval).Sub(now)
	capacity := l.interval * time.Duration(l.limit) // window, without the rounding
	if used > capacity {
		return Decision{Limit: l.limit, RetryAfter: used - capacity}, nil
	}
	if !known && len(l.next) >= maxLimiterKeys {
		for k := range l.next { // any one: cleaning all of them on every request would be slow
			delete(l.next, k)
			break
		}
	}
	l.next[key] = full.Add(l.interval)
	return Decision{Allowed: true, Limit: l.limit, Remaining: int((capacity - used) / l.interval)}, nil
}

// RateLimit answers 429 when the limiter says no. key says who is asking; requests
// with an empty key share one quota, so leaving out a header does not avoid it. If
// the limiter fails the request goes through.
func RateLimit(l Limiter, key func(*http.Request) string, log logger.Logger) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			d, err := l.Allow(r.Context(), key(r))
			if err != nil {
				if log != nil {
					log.Warning(r.Context(), "web.ratelimit", "the limiter failed, the request goes through", "error", redactor.Error(err))
				}
				next.ServeHTTP(w, r)
				return
			}
			h := w.Header()
			h.Set("X-RateLimit-Limit", strconv.Itoa(d.Limit))
			h.Set("X-RateLimit-Remaining", strconv.Itoa(d.Remaining))
			if !d.Allowed {
				seconds := max(1, int((d.RetryAfter+time.Second-1)/time.Second))
				h.Set("Retry-After", strconv.Itoa(seconds))
				WriteError(w, r, log, errors.ErrTooManyRequests())
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// ByIP is the usual key of RateLimit. IPv6 clients are grouped by /64, which is
// what one of them usually gets. Behind a proxy it needs RealIP before it.
func ByIP(r *http.Request) string {
	ip := ClientIP(r)
	switch {
	case !ip.IsValid():
		return ""
	case ip.Is4():
		return ip.String()
	}
	prefix, _ := ip.Prefix(64)
	return prefix.String()
}
