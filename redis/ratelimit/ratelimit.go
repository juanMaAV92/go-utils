// Package ratelimit counts requests in Redis, so that all the instances of a service
// share one limit. It is the Limiter of web.RateLimit.
package ratelimit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/juanMaAV92/go-utils/redis"
	"github.com/juanMaAV92/go-utils/web"
	goredis "github.com/redis/go-redis/v9"
)

// Limiter is a web.Limiter with the same behavior as web.MemoryLimiter.
type Limiter struct {
	c        *redis.Cache
	name     string
	limit    int
	interval time.Duration // between requests at a steady pace
}

var _ web.Limiter = (*Limiter)(nil)

// New allows limit requests per window for each key. The quota comes back little by
// little, not all at once at the end of the window. Limiters with the same name share
// their quotas, so they need the same limit and window.
func New(c *redis.Cache, name string, limit int, window time.Duration) (*Limiter, error) {
	if name == "" {
		return nil, errors.New("ratelimit: a name is required")
	}
	if limit <= 0 || window/time.Duration(max(limit, 1)) < time.Microsecond {
		return nil, fmt.Errorf("ratelimit: %d requests per %s is not a valid limit", limit, window)
	}
	return &Limiter{c: c, name: name, limit: limit, interval: window / time.Duration(limit)}, nil
}

// take is GCRA with the clock of Redis: the key keeps when the quota is full again.
// ARGV: microseconds between requests and limit. It returns whether the request is
// allowed, how many are left and how many microseconds to wait.
var take = goredis.NewScript(`
local time = redis.call('TIME')
local now = time[1] * 1000000 + time[2]
local interval, limit = tonumber(ARGV[1]), tonumber(ARGV[2])
local full = math.max(tonumber(redis.call('GET', KEYS[1]) or now), now) + interval
local used, capacity = full - now, interval * limit
if used > capacity then return {0, 0, used - capacity} end
redis.call('SET', KEYS[1], string.format('%.0f', full), 'PX', math.ceil(used / 1000))
return {1, math.floor((capacity - used) / interval), 0}
`)

// Allow counts one request of key. Redis never sees key, which may be a credential, but
// only its hash.
func (l *Limiter) Allow(ctx context.Context, key string) (web.Decision, error) {
	answer, err := l.c.RunScript(ctx, take, []string{l.key(key)}, l.interval.Microseconds(), l.limit).Int64Slice()
	if err != nil {
		return web.Decision{}, fmt.Errorf("ratelimit: %w", err)
	}
	if len(answer) != 3 {
		return web.Decision{}, errors.New("ratelimit: the script gave an unexpected answer")
	}
	return web.Decision{
		Allowed: answer[0] == 1, Limit: l.limit, Remaining: int(answer[1]),
		RetryAfter: time.Duration(answer[2]) * time.Microsecond,
	}, nil
}

func (l *Limiter) key(key string) string {
	hash := sha256.Sum256([]byte(key))
	return l.c.Key("~rl:" + l.name + ":" + hex.EncodeToString(hash[:]))
}
