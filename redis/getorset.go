package redis

import (
	"context"
	"crypto/rand"
	"errors"
	"reflect"
)

// slot is the place of a key at the moment in which it was read. In a group it keeps the
// mark of that moment, so what is computed from old data never appears after an
// Invalidate.
type slot struct {
	name string // different for each place, in Redis or not
	save func(ctx context.Context, stored any, o setOptions) error
	read func(ctx context.Context) (string, error)
}

// GetOrSet reads key as a T or, if it is not there, calls fn and stores what it returns.
// Callers of the same process that miss the same key at the same time share one call,
// and each gets its own copy of the value. The TTL and the other options are those of the
// one that started it, so use the same ones wherever you use the same key.
//
// The context of fn has the values of the one that started it, and is cancelled when all
// those waiting have left. Do not call GetOrSet inside a database transaction: the
// others would get, and Redis would keep, what is not committed yet.
//
// An error of fn is returned as it is and nothing is stored. If what is stored cannot be
// read as a T, it is computed and stored again. With WithNX, what another process stored
// meanwhile is not replaced: it is the answer, unless it cannot be read as a T.
func GetOrSet[T any](ctx context.Context, s Store, key string, fn func(ctx context.Context) (T, error), opts ...SetOption) (T, error) {
	var zero T
	c := s.cache()
	o, err := newSetOptions(opts...)
	if err != nil {
		return zero, err
	}
	if o.xx || o.keepTTL {
		return zero, errors.New("redis: GetOrSet writes keys that do not exist: WithXX and WithKeepTTL make no sense")
	}
	if err := s.check(key, o); err != nil {
		return zero, err
	}

	at, stored, err := s.lookup(ctx, key)
	canSave := true
	switch {
	case err == nil:
		out, err := decode[T](stored)
		if err == nil {
			return out, nil
		}
		c.warn(ctx, "get_or_set", "what was stored is replaced", err)
		o.nx = false
	case errors.Is(err, ErrKeyNotFound):
	case o.source && ended(ctx) == nil:
		c.warn(ctx, "get_or_set", "Redis failed, the answer comes from the source", err)
		canSave = false
	default:
		return zero, c.report(ctx, "get", err)
	}

	stored, err = c.flights.do(ctx, flightKey{at.name, reflect.TypeFor[T]()}, c.log, func(ctx context.Context) (string, error) {
		v, err := fn(ctx)
		if err != nil {
			return "", err
		}
		encoded, err := encode(v)
		if err != nil {
			return "", err
		}
		text := asString(encoded)
		if !canSave {
			return text, nil
		}
		err = at.save(ctx, encoded, o)
		switch {
		case err == nil:
			return text, nil
		case errors.Is(err, ErrKeyNotSet): // another process was faster
			theirs, err := at.read(ctx)
			if errors.Is(err, ErrKeyNotFound) {
				return text, nil
			}
			if err != nil && o.source {
				c.warn(ctx, "get_or_set", "what another process stored could not be read", err)
				return text, nil
			}
			if err == nil {
				if _, bad := decode[T](theirs); bad != nil {
					c.warn(ctx, "get_or_set", "what another process stored cannot be read as this type", bad)
					return text, nil
				}
			}
			return theirs, c.report(ctx, "get", err)
		case o.source:
			c.warn(ctx, "get_or_set", "the value was not stored", err)
			return text, nil
		}
		return "", c.report(ctx, "set", err)
	})
	if err != nil {
		return zero, err
	}
	return decode[T](stored)
}

func asString(encoded any) string {
	if s, ok := encoded.(string); ok {
		return s
	}
	b, _ := encoded.([]byte)
	return string(b)
}

func (c *Cache) check(key string, _ setOptions) error {
	if key == "" {
		return errNoKey
	}
	return nil
}

func (c *Cache) lookup(ctx context.Context, key string) (slot, string, error) {
	key = c.Key(key)
	read := func(ctx context.Context) (string, error) { return c.read(ctx, key, getOptions{}) }
	stored, err := read(ctx)
	return slot{
		name: key,
		save: func(ctx context.Context, stored any, o setOptions) error { return c.write(ctx, key, stored, o) },
		read: read,
	}, stored, err
}

func (g *Group) check(key string, o setOptions) error {
	switch {
	case g.name == "":
		return errNoGroup
	case key == "":
		return errNoKey
	case o.persist:
		return errors.New("redis: a key of a group has to expire")
	}
	return nil
}

func (g *Group) lookup(ctx context.Context, key string) (slot, string, error) {
	mark, stored, err := g.read(ctx, key, rand.Text(), getOptions{})
	return slot{
		name: g.mark + "\x00" + mark + "\x00" + key,
		save: func(ctx context.Context, stored any, o setOptions) error { return g.write(ctx, key, stored, o, mark) },
		read: func(ctx context.Context) (string, error) {
			_, stored, err := g.read(ctx, key, "", getOptions{})
			return stored, err
		},
	}, stored, err
}
