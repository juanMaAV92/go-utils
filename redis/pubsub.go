package redis

import (
	"context"
	"errors"

	goredis "github.com/redis/go-redis/v9"
)

// Publish sends message to those subscribed to channel at this moment. It is written as
// in Set. The name of the channel does not take the prefix of the keys.
func (c *Cache) Publish(ctx context.Context, channel string, message any) error {
	if channel == "" {
		return errors.New("redis: a channel is required")
	}
	stored, err := encode(message)
	if err != nil {
		return err
	}
	return c.fail(ctx, "publish", c.process(ctx, goredis.NewIntCmd(ctx, "publish", channel, stored)))
}

// Subscribe listens to channels until the caller closes the subscription.
func (c *Cache) Subscribe(ctx context.Context, channels ...string) *goredis.PubSub {
	return c.client.Subscribe(ctx, channels...)
}
