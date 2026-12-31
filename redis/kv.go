package redis

import (
	"context"
	"errors"
	"time"

	goredis "github.com/redis/go-redis/v9"
)

// NoExpiry is the TTL of a key that never expires.
const NoExpiry time.Duration = -1

var errNoKey = errors.New("redis: a key is required")

// Store is where Get and GetOrSet look: a *Cache or a *Group.
type Store interface {
	get(ctx context.Context, key string, o getOptions) (string, error)
	lookup(ctx context.Context, key string) (slot, string, error)
	check(key string, o setOptions) error
	cache() *Cache
}

func (c *Cache) cache() *Cache { return c }

// Get reads key as a T. If it is not there the error is ErrKeyNotFound, and if it holds
// something else, ErrCorrupt.
func Get[T any](ctx context.Context, s Store, key string, opts ...GetOption) (T, error) {
	var zero T
	if err := s.check(key, setOptions{}); err != nil {
		return zero, err
	}
	var o getOptions
	for _, opt := range opts {
		opt(&o)
	}
	stored, err := s.get(ctx, key, o)
	if err != nil {
		return zero, err
	}
	out, err := decode[T](stored)
	return out, s.cache().report(ctx, "get", err)
}

func (c *Cache) get(ctx context.Context, key string, o getOptions) (string, error) {
	stored, err := c.read(ctx, c.Key(key), o)
	return stored, c.report(ctx, "get", err)
}

// read takes the full name of a key. It does not log.
func (c *Cache) read(ctx context.Context, key string, o getOptions) (string, error) {
	var cmd *goredis.StringCmd
	var err error
	if o.remove {
		cmd = goredis.NewStringCmd(ctx, "getdel", key)
		err = c.process(ctx, cmd)
	} else {
		cmd = c.client.Get(ctx, key)
		err = cmd.Err()
	}
	if errors.Is(err, goredis.Nil) {
		return "", ErrKeyNotFound
	}
	return cmd.Val(), translate(ctx, "get", err)
}

// Set stores value: strings and bytes as they are, and the rest as JSON.
func (c *Cache) Set(ctx context.Context, key string, value any, opts ...SetOption) error {
	o, err := setOnly(opts)
	if err != nil {
		return err
	}
	if err := c.check(key, o); err != nil {
		return err
	}
	stored, err := encode(value)
	if err != nil {
		return err
	}
	return c.report(ctx, "set", c.write(ctx, c.Key(key), stored, o))
}

// write takes the full name of a key. It does not log.
func (c *Cache) write(ctx context.Context, key string, stored any, o setOptions) error {
	cmd := goredis.NewStatusCmd(ctx, setArgs(key, stored, o)...)
	var err error
	if o.nx || o.xx { // the second time, the answer would be about our own write
		err = c.process(ctx, cmd)
	} else {
		err = c.client.Process(ctx, cmd)
	}
	if errors.Is(err, goredis.Nil) {
		return ErrKeyNotSet
	}
	return translate(ctx, "set", err)
}

func setArgs(key string, stored any, o setOptions) []any {
	args := []any{"set", key, stored}
	switch {
	case o.keepTTL:
		args = append(args, "keepttl")
	case !o.persist:
		args = append(args, "px", o.ttl.Milliseconds())
	}
	switch {
	case o.nx:
		args = append(args, "nx")
	case o.xx:
		args = append(args, "xx")
	}
	return args
}

// Delete removes keys and returns how many of them existed.
func (c *Cache) Delete(ctx context.Context, keys ...string) (int64, error) {
	if len(keys) == 0 {
		return 0, nil
	}
	full := make([]string, len(keys))
	for i, k := range keys {
		full[i] = c.Key(k)
	}
	n, err := c.client.Del(ctx, full...).Result()
	return n, c.fail(ctx, "delete", err)
}

// Exists tells whether key is there.
func (c *Cache) Exists(ctx context.Context, key string) (bool, error) {
	if key == "" {
		return false, errNoKey
	}
	n, err := c.client.Exists(ctx, c.Key(key)).Result()
	return n > 0, c.fail(ctx, "exists", err)
}

// Increment adds delta, which may be negative, to the integer in key and returns the
// result. A missing key counts as 0, and is created without expiry.
func (c *Cache) Increment(ctx context.Context, key string, delta int64) (int64, error) {
	if key == "" {
		return 0, errNoKey
	}
	cmd := goredis.NewIntCmd(ctx, "incrby", c.Key(key), delta)
	err := c.process(ctx, cmd)
	return cmd.Val(), c.fail(ctx, "increment", err)
}

// Expire changes when key expires. If it is not there the error is ErrKeyNotFound.
func (c *Cache) Expire(ctx context.Context, key string, ttl time.Duration) error {
	if key == "" {
		return errNoKey
	}
	if err := checkTTL(ttl); err != nil {
		return err
	}
	found, err := c.client.PExpire(ctx, c.Key(key), ttl).Result()
	if err != nil {
		return c.fail(ctx, "expire", err)
	}
	if !found {
		return ErrKeyNotFound
	}
	return nil
}

// TTL returns how long key has left, or NoExpiry. If it is not there the error is
// ErrKeyNotFound.
func (c *Cache) TTL(ctx context.Context, key string) (time.Duration, error) {
	if key == "" {
		return 0, errNoKey
	}
	left, err := c.client.PTTL(ctx, c.Key(key)).Result()
	if err != nil {
		return 0, c.fail(ctx, "ttl", err)
	}
	if left == -2 {
		return 0, ErrKeyNotFound
	}
	return left, nil
}
