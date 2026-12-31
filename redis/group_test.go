package redis

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	goredis "github.com/redis/go-redis/v9"
)

func wantValue(t *testing.T, s Store, key, want string) {
	t.Helper()
	if got, err := Get[string](t.Context(), s, key); err != nil || got != want {
		t.Errorf("%s: got %q, %v; want %q", key, got, err, want)
	}
}

func wantMissing(t *testing.T, s Store, key string) {
	t.Helper()
	if got, err := Get[string](t.Context(), s, key); !errors.Is(err, ErrKeyNotFound) {
		t.Errorf("%s: got %q, %v; want it missing", key, got, err)
	}
}

func set(t *testing.T, s interface {
	Set(ctx context.Context, key string, value any, opts ...SetOption) error
}, key, value string, opts ...SetOption) {
	t.Helper()
	if err := s.Set(t.Context(), key, value, opts...); err != nil {
		t.Fatal(err)
	}
}

func keysOf(t *testing.T, c *Cache) []string {
	t.Helper()
	keys, err := c.Client().Keys(t.Context(), c.Key("*")).Result()
	if err != nil {
		t.Fatal(err)
	}
	return keys
}

func TestGroup_Invalidate(t *testing.T) {
	c, _ := open(t)
	a, b := c.Group("a"), c.Group("b")
	wantMissing(t, a, "k")
	if len(keysOf(t, c)) != 0 {
		t.Error("reading must not write")
	}
	set(t, a, "k", "a")
	set(t, a, "k2", "a2")
	set(t, b, "k", "b")
	set(t, c, "k", "alone")
	wantValue(t, a, "k", "a")
	if err := c.Group("a").Invalidate(t.Context()); err != nil {
		t.Fatal(err)
	}
	wantMissing(t, a, "k")
	wantMissing(t, a, "k2")
	wantValue(t, b, "k", "b")
	wantValue(t, c, "k", "alone")
	set(t, a, "k2", "new")
	wantMissing(t, a, "k")
	wantValue(t, a, "k2", "new")
	if err := c.Group("never used").Invalidate(t.Context()); err != nil {
		t.Error(err)
	}
}

func TestGroup_LostMark(t *testing.T) {
	c, _ := open(t)
	g := c.Group("g")
	set(t, g, "old", "1")
	if n := c.Client().Del(t.Context(), g.mark).Val(); n != 1 { // as an eviction does
		t.Fatal("the mark was not there")
	}
	set(t, g, "new", "2")
	wantMissing(t, g, "old")
	wantValue(t, g, "new", "2")
}

func TestGroup_NamesDoNotCollide(t *testing.T) {
	c, _ := open(t)
	set(t, c.Group("a:b"), "c", "1")
	set(t, c.Group("a"), "b:c", "2")
	wantValue(t, c.Group("a:b"), "c", "1")
	wantValue(t, c.Group("a"), "b:c", "2")
}

func TestGroup_Options(t *testing.T) {
	c, _ := open(t)
	g := c.Group("g")
	ctx := t.Context()
	if err := g.Set(ctx, "k", "1", WithXX()); !errors.Is(err, ErrKeyNotSet) {
		t.Errorf("got %v", err)
	}
	set(t, g, "k", "1", WithNX(), WithTTL(time.Hour))
	if err := g.Set(ctx, "k", "2", WithNX()); !errors.Is(err, ErrKeyNotSet) {
		t.Errorf("got %v", err)
	}
	set(t, g, "k", "3", WithXX(), WithKeepTTL())
	data := dataKeys(t, c)
	if left := c.Client().PTTL(ctx, data[0]).Val(); len(data) != 1 || left > time.Hour || left < 59*time.Minute {
		t.Errorf("got %v with TTL %s", data, left)
	}
	if got, err := Get[string](ctx, g, "k", WithDeleteAfterGet()); got != "3" || err != nil {
		t.Errorf("got %q, %v", got, err)
	}
	wantMissing(t, g, "k")
	set(t, g, "k", "4")
	set(t, g, "k2", "5")
	if n, err := g.Delete(ctx, "k", "k2", "missing"); n != 2 || err != nil {
		t.Errorf("got %d, %v", n, err)
	}
	if n, err := c.Group("never used").Delete(ctx, "k"); n != 0 || err != nil {
		t.Errorf("got %d, %v", n, err)
	}
	for name, err := range map[string]error{
		"no group": c.Group("").Set(ctx, "k", "v"),
		"no key":   g.Set(ctx, "", "v"),
	} {
		if err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	if _, err := Get[string](ctx, c.Group(""), "k"); err == nil || errors.Is(err, ErrKeyNotFound) {
		t.Errorf("got %v", err)
	}
}

func dataKeys(t *testing.T, c *Cache) []string {
	t.Helper()
	var out []string
	for _, k := range keysOf(t, c) {
		if strings.Contains(k, ":~d:") {
			out = append(out, k)
		}
	}
	return out
}

func TestGroup_NothingLivesForever(t *testing.T) {
	c, _ := open(t)
	g := c.Group("g")
	if err := g.Set(t.Context(), "k", "v", WithPersist()); err == nil {
		t.Error("want an error")
	}
	if keys := keysOf(t, c); len(keys) != 0 {
		t.Errorf("nothing must be written: %v", keys)
	}
	set(t, g, "a", "v")
	set(t, g, "b", "v", WithKeepTTL()) // of a key that did not exist
	keys := keysOf(t, c)
	if len(keys) != 3 {
		t.Errorf("got %v", keys)
	}
	for _, k := range keys {
		if left := c.Client().PTTL(t.Context(), k).Val(); left <= 0 {
			t.Errorf("%s never expires", k)
		}
	}
}

func TestGroup_MarkOutlivesData(t *testing.T) {
	c, _ := open(t)
	g := c.Group("g")
	const month = 30 * 24 * time.Hour
	set(t, g, "short", "v", WithTTL(time.Minute))
	set(t, g, "long", "v", WithTTL(month))
	set(t, g, "short2", "v", WithTTL(time.Minute))
	if left := c.Client().PTTL(t.Context(), g.mark).Val(); left < month-time.Minute {
		t.Errorf("the mark has %s left", left)
	}
}

func TestGroup_InvalidateCostIsFixed(t *testing.T) {
	c, _ := open(t)
	var sent []string
	c.Client().AddHook(countHook{&sent})
	for _, n := range []int{1, 1000} {
		g := c.Group(fmt.Sprint(n))
		for i := range n {
			set(t, g, fmt.Sprint(i), "v")
		}
		sent = nil
		if err := g.Invalidate(t.Context()); err != nil {
			t.Fatal(err)
		}
		if len(sent) != 1 || sent[0] != "del" {
			t.Errorf("with %d keys: %v", n, sent)
		}
	}
}

// countHook writes down the commands. It is not for concurrent use.
type countHook struct{ sent *[]string }

func (countHook) DialHook(next goredis.DialHook) goredis.DialHook { return next }

func (h countHook) ProcessHook(next goredis.ProcessHook) goredis.ProcessHook {
	return func(ctx context.Context, cmd goredis.Cmder) error {
		*h.sent = append(*h.sent, cmd.Name())
		return next(ctx, cmd)
	}
}

func (countHook) ProcessPipelineHook(next goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return next
}

// A lost answer makes go-redis send the same script again. If in between the group was
// invalidated, that must not bring back the mark of before.
func TestGroup_RepeatedAfterInvalidate(t *testing.T) {
	for name, run := range map[string]func(ctx context.Context, g *Group) error{
		"GetOrSet": func(ctx context.Context, g *Group) error {
			_, err := GetOrSet(ctx, g, "mine", func(context.Context) (string, error) { return "v", nil })
			return err
		},
		"Set": func(ctx context.Context, g *Group) error { return g.Set(ctx, "mine", "v") },
	} {
		t.Run(name, func(t *testing.T) {
			cfg := testConfig(t)
			other, err := New(t.Context(), cfg, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = other.Close(t.Context()) }()
			for _, s := range []*goredis.Script{readGroup, writeGroup} {
				if err := s.Load(t.Context(), other.Client()).Err(); err != nil {
					t.Fatal(err)
				}
			}
			g := other.Group("g")
			c, d := lossy(t, cfg, "evalsha")
			d.Lost = func() {
				if err := g.Set(t.Context(), "old", "old"); err != nil {
					t.Error(err)
				}
				if err := g.Invalidate(t.Context()); err != nil {
					t.Error(err)
				}
			}
			d.Arm()
			if err := run(t.Context(), c.Group("g")); err != nil {
				t.Fatal(err)
			}
			if d.Armed() {
				t.Fatal("no answer was lost")
			}
			wantMissing(t, g, "old")
			wantValue(t, g, "mine", "v")
		})
	}
}
