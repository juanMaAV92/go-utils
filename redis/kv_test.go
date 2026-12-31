package redis

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	goredis "github.com/redis/go-redis/v9"
)

type status string

type user struct {
	Name string
	Tags []string
}

type dated struct{ T time.Time }

func roundTrip[T any](t *testing.T, c *Cache, value T) {
	t.Helper()
	if err := c.Set(t.Context(), "k", value); err != nil {
		t.Errorf("%T: %v", value, err)
		return
	}
	if got, err := Get[T](t.Context(), c, "k"); err != nil || !reflect.DeepEqual(got, value) {
		t.Errorf("%T: got %v, %v; want %v", value, got, err, value)
	}
}

func TestSetGet_RoundTrip(t *testing.T) {
	c, _ := open(t)
	roundTrip(t, c, "")
	roundTrip(t, c, `text "quoted"`)
	roundTrip(t, c, []byte{0, 1, 0xff})
	roundTrip(t, c, -3)
	roundTrip(t, c, int64(math.MaxInt64))
	roundTrip(t, c, 1.5e-9)
	roundTrip(t, c, true)
	roundTrip(t, c, false)
	roundTrip(t, c, status("active"))
	roundTrip(t, c, user{"ana", []string{"a"}})
	roundTrip(t, c, []int{1, 2})
	roundTrip(t, c, &user{Name: "ana"})
	roundTrip(t, c, (*user)(nil))
	roundTrip(t, c, time.Date(2026, 1, 2, 3, 4, 5, 6, time.UTC))
}

func TestSet_Rejects(t *testing.T) {
	c, _ := open(t)
	for name, err := range map[string]error{
		"nil":       c.Set(t.Context(), "k", nil),
		"empty key": c.Set(t.Context(), "", "v"),
		"channel":   c.Set(t.Context(), "k", make(chan int)),
		"NaN":       c.Set(t.Context(), "k", math.NaN()),
		"NX and XX": c.Set(t.Context(), "k", "v", WithNX(), WithXX()),
		"TTL 0":     c.Set(t.Context(), "k", "v", WithTTL(0)),
		"TTL < 0":   c.Set(t.Context(), "k", "v", WithTTL(-time.Second)),
		"TTL 1µs":   c.Set(t.Context(), "k", "v", WithTTL(time.Microsecond)),
	} {
		if err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	if ok, err := c.Exists(t.Context(), "k"); ok || err != nil {
		t.Errorf("nothing must be written: %v, %v", ok, err)
	}
}

func TestGet_ReadsWhatV2Stored(t *testing.T) {
	c, _ := open(t)
	raw := func(value string) { c.Client().Set(t.Context(), c.Key("k"), value, time.Minute) }
	raw("1")
	if got, err := Get[bool](t.Context(), c, "k"); !got || err != nil {
		t.Errorf("got %v, %v", got, err)
	}
	raw("0")
	if got, err := Get[bool](t.Context(), c, "k"); got || err != nil {
		t.Errorf("got %v, %v", got, err)
	}
	raw(`{"Name":"ana"}`)
	if got, err := Get[user](t.Context(), c, "k"); got.Name != "ana" || err != nil {
		t.Errorf("got %v, %v", got, err)
	}
}

func wantTTL(t *testing.T, c *Cache, key string, low, high time.Duration) {
	t.Helper()
	if got, err := c.TTL(t.Context(), key); err != nil || got <= low || got > high {
		t.Errorf("TTL of %s: got %s, %v; want between %s and %s", key, got, err, low, high)
	}
}

func TestSet_Conditions(t *testing.T) {
	c, _ := open(t)
	ctx := t.Context()
	if err := c.Set(ctx, "k", "1", WithXX()); !errors.Is(err, ErrKeyNotSet) {
		t.Errorf("XX on a missing key: %v", err)
	}
	if err := c.Set(ctx, "k", "1", WithNX(), WithTTL(time.Hour)); err != nil {
		t.Error(err)
	}
	if err := c.Set(ctx, "k", "2", WithNX()); !errors.Is(err, ErrKeyNotSet) {
		t.Errorf("NX on an existing key: %v", err)
	}
	if err := c.Set(ctx, "k", "3", WithXX(), WithKeepTTL()); err != nil {
		t.Error(err)
	}
	if got, _ := Get[string](ctx, c, "k"); got != "3" {
		t.Errorf("got %q", got)
	}
	wantTTL(t, c, "k", 59*time.Minute, time.Hour)

	_ = c.Set(ctx, "default", "v")
	wantTTL(t, c, "default", 7*24*time.Hour-time.Minute, 7*24*time.Hour)
	_ = c.Set(ctx, "forever", "v", WithPersist())
	if got, err := c.TTL(ctx, "forever"); got != NoExpiry || err != nil {
		t.Errorf("got %s, %v", got, err)
	}
	// Read from the command: by the time a short TTL is asked for, it may have ended.
	o, err := newSetOptions(WithTTL(1500 * time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	if args := setArgs("k", "v", o); !reflect.DeepEqual(args, []any{"set", "k", "v", "px", int64(1500)}) {
		t.Errorf("got %v", args)
	}
}

func TestGet_Missing(t *testing.T) {
	c, log := open(t)
	if _, err := Get[string](t.Context(), c, "k"); !errors.Is(err, ErrKeyNotFound) {
		t.Errorf("got %v", err)
	}
	if _, err := Get[string](t.Context(), c, ""); err == nil || errors.Is(err, ErrKeyNotFound) {
		t.Errorf("empty key: got %v", err)
	}
	if log.Text() != "" {
		t.Errorf("a miss is not a failure: %s", log.Text())
	}
}

func TestGet_Corrupt(t *testing.T) {
	c, log := open(t)
	_ = c.Set(t.Context(), "ana@x.com", `{"T":"hunter2"}`)
	_, err := Get[dated](t.Context(), c, "ana@x.com")
	var cause *time.ParseError
	if !errors.Is(err, ErrCorrupt) || !errors.As(err, &cause) {
		t.Fatalf("got %v", err)
	}
	if !strings.Contains(err.Error(), "redis.dated") {
		t.Errorf("it must say the type: %v", err)
	}
	if text := err.Error() + log.Text(); strings.Contains(text, "hunter2") || strings.Contains(text, "ana@") {
		t.Errorf("got %s", text)
	}
}

func TestGet_DeleteAfterGet(t *testing.T) {
	c, _ := open(t)
	_ = c.Set(t.Context(), "otp", "998877")
	var got atomic.Int32
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			v, err := Get[string](t.Context(), c, "otp", WithDeleteAfterGet())
			switch {
			case err == nil && v == "998877":
				got.Add(1)
			case !errors.Is(err, ErrKeyNotFound):
				t.Errorf("got %q, %v", v, err)
			}
		})
	}
	wg.Wait()
	if got.Load() != 1 {
		t.Errorf("%d readers got it", got.Load())
	}
}

func TestDelete_Count(t *testing.T) {
	c, _ := open(t)
	_ = c.Set(t.Context(), "a", "1")
	_ = c.Set(t.Context(), "b", "1")
	if n, err := c.Delete(t.Context(), "a", "b", "missing"); n != 2 || err != nil {
		t.Errorf("got %d, %v", n, err)
	}
	if n, err := c.Delete(t.Context()); n != 0 || err != nil {
		t.Errorf("got %d, %v", n, err)
	}
}

func TestIncrement(t *testing.T) {
	c, log := open(t)
	if n, err := c.Increment(t.Context(), "n", 5); n != 5 || err != nil {
		t.Errorf("got %d, %v", n, err)
	}
	if n, err := c.Increment(t.Context(), "n", -7); n != -2 || err != nil {
		t.Errorf("got %d, %v", n, err)
	}
	if n, err := Get[int](t.Context(), c, "n"); n != -2 || err != nil {
		t.Errorf("got %d, %v", n, err)
	}
	_ = c.Set(t.Context(), "text", "hunter2")
	if _, err := c.Increment(t.Context(), "text", 1); err == nil || !strings.Contains(err.Error(), "not an integer") {
		t.Errorf("got %v", err)
	}
	if len(log.Entries()) != 1 {
		t.Errorf("got %s", log.Text())
	}
}

func TestExpire(t *testing.T) {
	c, _ := open(t)
	if err := c.Expire(t.Context(), "k", time.Minute); !errors.Is(err, ErrKeyNotFound) {
		t.Errorf("got %v", err)
	}
	_ = c.Set(t.Context(), "k", "v")
	for _, ttl := range []time.Duration{0, -1, time.Microsecond} {
		if err := c.Expire(t.Context(), "k", ttl); err == nil {
			t.Errorf("%s: want an error", ttl)
		}
	}
	if err := c.Expire(t.Context(), "k", time.Minute); err != nil {
		t.Error(err)
	}
	wantTTL(t, c, "k", 50*time.Second, time.Minute)
	if _, err := c.TTL(t.Context(), "missing"); !errors.Is(err, ErrKeyNotFound) {
		t.Errorf("got %v", err)
	}
}

func TestSets(t *testing.T) {
	c, _ := open(t)
	ctx := t.Context()
	if got, err := c.GetSetMembers(ctx, "s"); got == nil || len(got) != 0 || err != nil {
		t.Errorf("got %v, %v", got, err)
	}
	if err := c.AddToSet(ctx, "s", []string{"a", "b"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := c.TTL(ctx, "s"); got != NoExpiry {
		t.Errorf("got %s", got)
	}
	if ok, err := c.ExistsInSet(ctx, "s", "a"); !ok || err != nil {
		t.Errorf("got %v, %v", ok, err)
	}
	if err := c.RemoveFromSet(ctx, "s", []string{"a", "b"}); err != nil {
		t.Error(err)
	}
	if ok, _ := c.Exists(ctx, "s"); ok {
		t.Error("an empty set must not stay")
	}
	for name, err := range map[string]error{
		"no members":  c.AddToSet(ctx, "s", nil),
		"NX":          c.AddToSet(ctx, "s", []string{"a"}, WithNX()),
		"KEEPTTL":     c.AddToSet(ctx, "s", []string{"a"}, WithKeepTTL()),
		"TTL 0":       c.AddToSet(ctx, "s", []string{"a"}, WithTTL(0)),
		"remove none": c.RemoveFromSet(ctx, "s", nil),
	} {
		if err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestAddToSet_Many(t *testing.T) {
	c, _ := open(t)
	members := make([]string, 9000)
	for i := range members {
		members[i] = time.Duration(i).String()
	}
	if err := c.AddToSet(t.Context(), "s", members, WithTTL(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got, err := c.GetSetMembers(t.Context(), "s"); len(got) != 9000 || err != nil {
		t.Errorf("got %d, %v", len(got), err)
	}
	wantTTL(t, c, "s", 59*time.Minute, time.Hour)
}

func TestPublishSubscribe(t *testing.T) {
	c, _ := open(t)
	channel := c.Key("events") // the package adds no prefix to channels
	sub := c.Subscribe(t.Context(), channel)
	defer func() { _ = sub.Close() }()
	if _, err := sub.Receive(t.Context()); err != nil { // confirms the subscription
		t.Fatal(err)
	}
	if err := c.Publish(t.Context(), channel, user{Name: "ana"}); err != nil {
		t.Fatal(err)
	}
	if err := c.Publish(t.Context(), "", "x"); err == nil {
		t.Error("want an error without a channel")
	}
	msg, err := sub.ReceiveMessage(t.Context())
	if err != nil || msg.Payload != `{"Name":"ana","Tags":null}` {
		t.Errorf("got %v, %v", msg, err)
	}
}

var increase = goredis.NewScript(`return redis.call('INCR', KEYS[1])`)

func TestLostReply(t *testing.T) {
	type check func(t *testing.T, c *Cache, direct *goredis.Client)
	stored := func(key, want string) check {
		return func(t *testing.T, c *Cache, direct *goredis.Client) {
			if got := direct.Get(t.Context(), c.Key(key)).Val(); got != want {
				t.Errorf("stored %q, want %q", got, want)
			}
		}
	}
	for name, tc := range map[string]struct {
		word  string
		once  bool
		run   func(ctx context.Context, c *Cache) error
		check check
	}{
		"increment": {"incrby", true, func(ctx context.Context, c *Cache) error {
			_, err := c.Increment(ctx, "n", 1)
			return err
		}, stored("n", "1")},
		"NX": {"nx", true, func(ctx context.Context, c *Cache) error {
			return c.Set(ctx, "lock", "mine", WithNX())
		}, stored("lock", "mine")},
		"get and delete": {"getdel", true, func(ctx context.Context, c *Cache) error {
			_, err := Get[string](ctx, c, "old", WithDeleteAfterGet())
			return err
		}, stored("old", "")},
		"publish": {"publish", true, func(ctx context.Context, c *Cache) error {
			return c.Publish(ctx, c.Key("events"), "x")
		}, nil},
		"script": {"evalsha", true, func(ctx context.Context, c *Cache) error {
			return c.RunScript(ctx, increase, []string{c.Key("n")}).Err()
		}, stored("n", "1")},
		"repeatable script": {"evalsha", false, func(ctx context.Context, c *Cache) error {
			return c.RunRepeatable(ctx, increase, []string{c.Key("n")}).Err()
		}, stored("n", "2")},
		"get": {"get", false, func(ctx context.Context, c *Cache) error {
			_, err := Get[string](ctx, c, "old")
			return err
		}, nil},
		"set": {"set", false, func(ctx context.Context, c *Cache) error {
			return c.Set(ctx, "n", "1")
		}, stored("n", "1")},
	} {
		for _, hang := range []bool{false, true} {
			if hang && !tc.once {
				continue // the caller has no time left to repeat it
			}
			t.Run(fmt.Sprintf("%s/hang=%t", name, hang), func(t *testing.T) {
				cfg := testConfig(t)
				direct := goredis.NewClient(cfg.options())
				defer func() { _ = direct.Close() }()
				direct.Set(t.Context(), cfg.KeyPrefix+":old", "v", time.Minute)
				if err := increase.Load(t.Context(), direct).Err(); err != nil {
					t.Fatal(err)
				}
				c, d := lossy(t, cfg, "\n"+tc.word+"\r")
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if hang {
					// The caller gives up while it waits for the answer.
					d.Hang = true
					var stop context.CancelFunc
					ctx, stop = context.WithTimeout(ctx, 200*time.Millisecond)
					defer stop()
				}
				d.Arm()
				err := tc.run(ctx, c)
				if d.Armed() {
					t.Fatal("no answer was lost")
				}
				if tc.once != (err != nil) {
					t.Fatalf("got %v", err)
				}
				if tc.once && (!errors.Is(err, ErrMaybeApplied) || !strings.Contains(err.Error(), "may have been applied")) {
					t.Errorf("it must say that it may have been applied: %v", err)
				}
				if hang && !errors.Is(err, context.DeadlineExceeded) {
					t.Errorf("got %v", err)
				}
				if tc.check != nil {
					tc.check(t, c, direct)
				}
			})
		}
	}
}

func TestRunScript_ErrorHidesArguments(t *testing.T) {
	c, _ := open(t)
	script := goredis.NewScript(`return redis.error_reply('ERR bad ' .. ARGV[1])`)
	for _, cmd := range []*goredis.Cmd{c.RunScript(t.Context(), script, nil, "hunter2"), c.RunRepeatable(t.Context(), script, nil, "hunter2")} {
		if err := cmd.Err(); err == nil || strings.Contains(err.Error(), "hunter2") {
			t.Errorf("got %v", err)
		}
	}
	empty := goredis.NewScript(`return false`)
	if err := c.RunScript(t.Context(), empty, nil).Err(); !errors.Is(err, goredis.Nil) {
		t.Errorf("got %v", err)
	}
}

func TestRunScript_NotLoaded(t *testing.T) {
	c, _ := open(t)
	script := goredis.NewScript("return '" + c.Key("unique") + "'") // Redis has never seen it
	for range 2 {
		if got, err := c.RunScript(t.Context(), script, nil).Text(); got != c.Key("unique") || err != nil {
			t.Errorf("got %q, %v", got, err)
		}
	}
}
