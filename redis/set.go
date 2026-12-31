package redis

import (
	"context"
	"errors"

	goredis "github.com/redis/go-redis/v9"
)

var errNoMembers = errors.New("redis: at least one member is required")

// AddToSet adds members to the set in key. Unlike Set it leaves the expiry of the key
// as it is; WithTTL and WithPersist change it, and no other option is allowed.
func (c *Cache) AddToSet(ctx context.Context, key string, members []string, opts ...SetOption) error {
	if key == "" {
		return errNoKey
	}
	if len(members) == 0 {
		return errNoMembers
	}
	o, err := setOnly(opts)
	if err != nil {
		return err
	}
	if o.nx || o.xx || o.keepTTL || o.jitter != 0 {
		return errors.New("redis: AddToSet takes only WithTTL and WithPersist")
	}
	key = c.Key(key)
	if len(opts) == 0 {
		return c.fail(ctx, "set_add", c.client.SAdd(ctx, key, toAny(members)...).Err())
	}
	_, err = c.client.TxPipelined(ctx, func(p goredis.Pipeliner) error {
		p.SAdd(ctx, key, toAny(members)...)
		if o.persist {
			p.Persist(ctx, key)
		} else {
			p.PExpire(ctx, key, o.ttl)
		}
		return nil
	})
	return c.fail(ctx, "set_add", err)
}

// RemoveFromSet removes members from the set in key. An empty set no longer exists.
func (c *Cache) RemoveFromSet(ctx context.Context, key string, members []string) error {
	if key == "" {
		return errNoKey
	}
	if len(members) == 0 {
		return errNoMembers
	}
	return c.fail(ctx, "set_remove", c.client.SRem(ctx, c.Key(key), toAny(members)...).Err())
}

// GetSetMembers returns the members of the set in key, in no order. If it is not there
// the result is empty.
func (c *Cache) GetSetMembers(ctx context.Context, key string) ([]string, error) {
	if key == "" {
		return nil, errNoKey
	}
	members, err := c.client.SMembers(ctx, c.Key(key)).Result()
	return members, c.fail(ctx, "set_members", err)
}

// ExistsInSet tells whether member is in the set in key.
func (c *Cache) ExistsInSet(ctx context.Context, key, member string) (bool, error) {
	if key == "" {
		return false, errNoKey
	}
	found, err := c.client.SIsMember(ctx, c.Key(key), member).Result()
	return found, c.fail(ctx, "set_exists", err)
}

func toAny(in []string) []any {
	out := make([]any, len(in))
	for i, s := range in {
		out[i] = s
	}
	return out
}
