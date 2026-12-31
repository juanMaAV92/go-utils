// Package redis is a cache on Redis with typed reads, groups that are invalidated in
// one operation, and errors, logs and traces that never show keys nor values.
package redis

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/juanMaAV92/go-utils/logger"
	"github.com/juanMaAV92/go-utils/retry"
	"github.com/redis/go-redis/extra/redisotel/v9"
	goredis "github.com/redis/go-redis/v9"
)

// Cache is a pool of connections to Redis. It is safe for concurrent use.
type Cache struct {
	client *goredis.Client
	prefix string
	log    logger.Logger

	flights flights
}

type options struct {
	client     []func(*goredis.Options)
	retryDelay time.Duration
}

// Option configures New.
type Option func(*options)

// WithClientOptions changes what Config does not cover, such as a TLS certificate. It
// runs last.
func WithClientOptions(fn func(*goredis.Options)) Option {
	return func(o *options) { o.client = append(o.client, fn) }
}

// New connects and checks that Redis answers. It tries three times, but only once if
// the credentials are wrong. log is optional.
func New(ctx context.Context, cfg Config, log logger.Logger, opts ...Option) (*Cache, error) {
	o := options{retryDelay: time.Second}
	for _, opt := range opts {
		opt(&o)
	}
	cfg = cfg.withDefaults()
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	c, err := newCache(cfg, log, o)
	if err != nil {
		return nil, err
	}
	if err := connect(ctx, o.retryDelay, func(ctx context.Context) error { return c.client.Ping(ctx).Err() }); err != nil {
		_ = c.client.Close()
		return nil, err
	}
	return c, nil
}

func newCache(cfg Config, log logger.Logger, o options) (*Cache, error) {
	clientOptions := cfg.options()
	for _, fn := range o.client {
		fn(clientOptions)
	}
	client := goredis.NewClient(clientOptions)
	// The statement would have the keys and the values.
	if err := redisotel.InstrumentTracing(client, redisotel.WithDBStatement(false), redisotel.WithCallerEnabled(false)); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("redis: traces: %w", err)
	}
	client.AddHook(hideHook{})
	if err := redisotel.InstrumentMetrics(client); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("redis: metrics: %w", err)
	}
	return &Cache{client: client, prefix: cfg.KeyPrefix, log: log}, nil
}

func connect(ctx context.Context, retryDelay time.Duration, ping func(ctx context.Context) error) error {
	policy := retry.Policy{Attempts: 3, BaseDelay: retryDelay, Retryable: canReconnect}
	_, err := retry.Do(ctx, policy, func(ctx context.Context) (struct{}, error) { return struct{}{}, ping(ctx) })
	if err != nil {
		return translate(ctx, "connect", err)
	}
	return nil
}

func canReconnect(err error) bool {
	text := err.Error()
	return !strings.Contains(text, "WRONGPASS") && !strings.Contains(text, "NOAUTH")
}

// Client gives direct access to go-redis, for what this package does not cover. Its
// keys need Key.
func (c *Cache) Client() *goredis.Client { return c.client }

// Key returns the name of key in Redis, with the prefix of the Config.
func (c *Cache) Key(key string) string {
	if c.prefix == "" {
		return key
	}
	return c.prefix + ":" + key
}

// Ping checks that Redis answers. It fits in web.Check.
func (c *Cache) Ping(ctx context.Context) error {
	return c.fail(ctx, "ping", c.client.Ping(ctx).Err())
}

// Close closes the connections. It fits in web.Server.OnClose.
func (c *Cache) Close(context.Context) error {
	if err := c.client.Close(); err != nil {
		return fmt.Errorf("redis: close: %w", err)
	}
	return nil
}
