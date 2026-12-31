package redis

import (
	"context"
	"crypto/rand"
	"errors"
	"time"

	goredis "github.com/redis/go-redis/v9"
)

// Group is a part of a Cache that is invalidated all at once, for instance everything
// that was read about one customer.
//
// The name of each key in Redis has the mark of its group, a random text. To invalidate
// is to forget the mark: it costs the same with ten keys as with a million, and the old
// ones, which nobody can find any more, expire on their own. If Redis loses the mark the
// result is the same.
type Group struct {
	c    *Cache
	name string
	mark string // name in Redis of the key with the mark
}

// Group returns the group called name. It does not ask anything to Redis.
func (c *Cache) Group(name string) *Group {
	return &Group{c: c, name: name, mark: c.Key("~g:" + name)}
}

// unusedMark is how long the mark of a group lives until something is written in it.
const unusedMark = 10 * time.Minute

var errNoGroup = errors.New("redis: a group needs a name")

func (g *Group) check(keys ...string) error {
	if g.name == "" {
		return errNoGroup
	}
	for _, k := range keys {
		if k == "" {
			return errNoKey
		}
	}
	return nil
}

func (g *Group) cache() *Cache { return g.c }

// data is what goes before the mark in the name of the keys of any group.
func (g *Group) data() string { return g.c.Key("~d:") }

// readGroup returns the mark and the value. ARGV: data, key, mark to create if there is
// none or ”, its TTL, and 'del' to delete the value.
var readGroup = goredis.NewScript(`
local mark = redis.call('GET', KEYS[1])
if not mark then
	if ARGV[3] == '' then return {false, false} end
	redis.call('SET', KEYS[1], ARGV[3], 'PX', ARGV[4])
	return {ARGV[3], false}
end
local key = ARGV[1] .. mark .. ':' .. ARGV[2]
local value = redis.call('GET', key)
if value and ARGV[5] == 'del' then redis.call('DEL', key) end
return {mark, value}
`)

// writeGroup returns 1 if it wrote. ARGV: data, key, value, TTL, 'nx', 'xx' or ”,
// 'keepttl' or ”, the mark to create if there is none, and the only mark that is good
// or ”.
var writeGroup = goredis.NewScript(`
local mark = redis.call('GET', KEYS[1])
if ARGV[8] ~= '' and mark ~= ARGV[8] then return 2 end
if not mark then
	if ARGV[5] == 'xx' then return 0 end
	mark = ARGV[7]
	redis.call('SET', KEYS[1], mark, 'PX', ARGV[4])
end
local key = ARGV[1] .. mark .. ':' .. ARGV[2]
local exists = redis.call('EXISTS', key) == 1
if (ARGV[5] == 'nx' and exists) or (ARGV[5] == 'xx' and not exists) then return 0 end
if ARGV[6] == 'keepttl' and exists then
	redis.call('SET', key, ARGV[3], 'KEEPTTL')
else
	redis.call('SET', key, ARGV[3], 'PX', ARGV[4])
end
if redis.call('PTTL', KEYS[1]) < tonumber(ARGV[4]) then redis.call('PEXPIRE', KEYS[1], ARGV[4]) end
return 1
`)

// deleteGroup returns how many of the keys in ARGV, after data, existed.
var deleteGroup = goredis.NewScript(`
local mark = redis.call('GET', KEYS[1])
if not mark then return 0 end
local n = 0
for i = 2, #ARGV do n = n + redis.call('DEL', ARGV[1] .. mark .. ':' .. ARGV[i]) end
return n
`)

func (g *Group) get(ctx context.Context, key string, o getOptions) (string, error) {
	if err := g.check(key); err != nil {
		return "", err
	}
	_, stored, err := g.read(ctx, key, "", o)
	return stored, err
}

// read returns the mark of the group and the value of key. If there is no mark and
// newMark is not empty, that one is set.
func (g *Group) read(ctx context.Context, key, newMark string, o getOptions) (mark, stored string, err error) {
	keys, args := []string{g.mark}, []any{g.data(), key, newMark, unusedMark.Milliseconds(), ""}
	var cmd *goredis.Cmd
	if o.remove {
		args[4] = "del"
		cmd = g.c.RunScript(ctx, readGroup, keys, args...)
		err = maybeApplied(cmd.Err())
	} else {
		cmd = g.c.RunRepeatable(ctx, readGroup, keys, args...)
		err = cmd.Err()
	}
	if err != nil {
		return "", "", g.c.fail(ctx, "get", err)
	}
	answer, _ := cmd.Val().([]any)
	if len(answer) != 2 {
		return "", "", g.c.fail(ctx, "get", errors.New("the script gave an unexpected answer"))
	}
	mark, _ = answer[0].(string)
	stored, found := answer[1].(string)
	if !found {
		return mark, "", ErrKeyNotFound
	}
	return mark, stored, nil
}

// Set is Cache.Set in the group, where everything has to expire: WithPersist is an
// error. If value was read before an Invalidate and written after it, it stays: GetOrSet
// has no such problem.
func (g *Group) Set(ctx context.Context, key string, value any, opts ...SetOption) error {
	if err := g.check(key); err != nil {
		return err
	}
	o, err := newSetOptions(opts...)
	if err != nil {
		return err
	}
	stored, err := encode(value)
	if err != nil {
		return err
	}
	return g.write(ctx, key, stored, o, "")
}

// write writes only if the mark of the group is onlyMark, or any if that is empty.
func (g *Group) write(ctx context.Context, key string, stored any, o setOptions, onlyMark string) error {
	if o.persist {
		return errors.New("redis: a key of a group has to expire")
	}
	mode, keep := "", ""
	switch {
	case o.nx:
		mode = "nx"
	case o.xx:
		mode = "xx"
	}
	if o.keepTTL {
		keep = "keepttl"
	}
	args := []any{g.data(), key, stored, o.ttl.Milliseconds(), mode, keep, rand.Text(), onlyMark}
	var cmd *goredis.Cmd
	var err error
	if mode != "" {
		cmd = g.c.RunScript(ctx, writeGroup, []string{g.mark}, args...)
		err = maybeApplied(cmd.Err())
	} else {
		cmd = g.c.RunRepeatable(ctx, writeGroup, []string{g.mark}, args...)
		err = cmd.Err()
	}
	if err != nil {
		return g.c.fail(ctx, "set", err)
	}
	if n, _ := cmd.Int(); n == 0 {
		return ErrKeyNotSet
	}
	return nil // 2 is a value of before an Invalidate: it is not needed any more
}

// Delete removes keys of the group and returns how many of them existed.
func (g *Group) Delete(ctx context.Context, keys ...string) (int64, error) {
	if err := g.check(); err != nil || len(keys) == 0 {
		return 0, err
	}
	args := make([]any, 0, len(keys)+1)
	args = append(append(args, g.data()), toAny(keys)...)
	n, err := g.c.RunRepeatable(ctx, deleteGroup, []string{g.mark}, args...).Int64()
	return n, g.c.fail(ctx, "delete", err)
}

// Invalidate makes everything in the group disappear. Do it after the change that
// leaves it old is committed, not before.
func (g *Group) Invalidate(ctx context.Context) error {
	if err := g.check(); err != nil {
		return err
	}
	return g.c.fail(ctx, "invalidate", g.c.client.Del(ctx, g.mark).Err())
}
