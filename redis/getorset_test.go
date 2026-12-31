package redis

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/juanMaAV92/go-utils/logger"
	goredis "github.com/redis/go-redis/v9"
)

// value returns a source that counts its calls.
func value[T any](v T, calls *atomic.Int32) func(context.Context) (T, error) {
	return func(context.Context) (T, error) { calls.Add(1); return v, nil }
}

func TestGetOrSet_HitAndMiss(t *testing.T) {
	c, _ := open(t)
	for name, s := range map[string]Store{"cache": c, "group": c.Group("g")} {
		var calls atomic.Int32
		for range 3 {
			got, err := GetOrSet(t.Context(), s, "k", value(user{Name: "ana"}, &calls), WithTTL(time.Hour))
			if err != nil || got.Name != "ana" {
				t.Errorf("%s: got %v, %v", name, got, err)
			}
		}
		if calls.Load() != 1 {
			t.Errorf("%s: %d calls", name, calls.Load())
		}
	}
	wantTTL(t, c, "k", 59*time.Minute, time.Hour)
}

func TestGetOrSet_SourceError(t *testing.T) {
	c, _ := open(t)
	mine := errors.New("mine")
	for range 2 {
		_, err := GetOrSet(t.Context(), c, "k", func(context.Context) (int, error) { return 1, mine })
		if err != mine { //nolint:errorlint // it must be the same error, not one that wraps it
			t.Errorf("got %v", err)
		}
	}
	wantMissing(t, c, "k")
}

// waiting waits until n callers share the only work in progress.
func waiting(t *testing.T, c *Cache, n int) {
	t.Helper()
	for limit := time.Now().Add(20 * time.Second); time.Now().Before(limit); time.Sleep(time.Millisecond) {
		c.flights.mu.Lock()
		got := 0
		for _, f := range c.flights.running {
			got += f.waiting
		}
		c.flights.mu.Unlock()
		if got == n {
			return
		}
	}
	t.Fatalf("there were never %d waiting", n)
}

func TestGetOrSet_SharesTheWork(t *testing.T) {
	c, _ := open(t)
	var calls atomic.Int32
	release := make(chan struct{})
	results := make([][]int, 50)
	var wg sync.WaitGroup
	for i := range results {
		wg.Go(func() {
			got, err := GetOrSet(t.Context(), c, "k", func(context.Context) ([]int, error) {
				calls.Add(1)
				<-release
				return []int{1, 2}, nil
			})
			if err != nil {
				t.Error(err)
			}
			results[i] = got
		})
	}
	waiting(t, c, len(results))
	close(release)
	wg.Wait()
	if calls.Load() != 1 {
		t.Errorf("%d calls", calls.Load())
	}
	results[0][0] = 99
	for _, r := range results[1:] {
		if !slices.Equal(r, []int{1, 2}) {
			t.Fatalf("a caller changed the value of another: %v", r)
		}
	}
}

func TestGetOrSet_DifferentTypes(t *testing.T) {
	c, _ := open(t)
	release := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		got, err := GetOrSet(t.Context(), c, "k", func(context.Context) (int, error) { <-release; return 1, nil })
		if got != 1 || err != nil {
			t.Errorf("got %v, %v", got, err)
		}
	})
	wg.Go(func() {
		got, err := GetOrSet(t.Context(), c, "k", func(context.Context) (string, error) { <-release; return "a", nil })
		if got != "a" || err != nil {
			t.Errorf("got %v, %v", got, err)
		}
	})
	waiting(t, c, 2)
	close(release)
	wg.Wait()
}

func TestGetOrSet_TheFirstLeaves(t *testing.T) {
	c, _ := open(t)
	type key struct{}
	first, leave := context.WithCancel(context.WithValue(t.Context(), key{}, "kept"))
	release := make(chan struct{})
	source := func(ctx context.Context) (string, error) {
		<-release
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		v, _ := ctx.Value(key{}).(string)
		return v, nil
	}
	left := make(chan error, 1)
	go func() {
		_, err := GetOrSet(first, c, "k", source)
		left <- err
	}()
	waiting(t, c, 1)
	second := make(chan string, 1)
	go func() {
		v, err := GetOrSet(t.Context(), c, "k", source)
		if err != nil {
			t.Error(err)
		}
		second <- v
	}()
	waiting(t, c, 2)
	leave()
	if err := <-left; !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
	close(release)
	if v := <-second; v != "kept" {
		t.Errorf("got %q", v)
	}
}

func TestGetOrSet_EveryoneLeaves(t *testing.T) {
	c, _ := open(t)
	ctx, leave := context.WithCancel(t.Context())
	cancelled := make(chan struct{})
	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			_, _ = GetOrSet(ctx, c, "k", func(ctx context.Context) (int, error) {
				<-ctx.Done()
				close(cancelled)
				return 0, ctx.Err()
			})
		})
	}
	waiting(t, c, 2)
	leave()
	wg.Wait()
	<-cancelled
	var calls atomic.Int32
	if got, err := GetOrSet(t.Context(), c, "k", value(7, &calls)); got != 7 || err != nil {
		t.Errorf("the next one must not join what was abandoned: %v, %v", got, err)
	}
}

func TestGetOrSet_Panic(t *testing.T) {
	c, log := open(t)
	release := make(chan struct{})
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			_, err := GetOrSet(t.Context(), c, "k", func(context.Context) (int, error) { <-release; panic("boom") })
			if err == nil || !strings.Contains(err.Error(), "panic") {
				t.Errorf("got %v", err)
			}
		})
	}
	waiting(t, c, 3)
	close(release)
	wg.Wait()
	if n := len(log.Entries(logger.ErrorLevel)); n != 1 || !strings.Contains(log.Text(), "getorset_test.go") {
		t.Errorf("want one line with the stack: %s", log.Text())
	}
	var calls atomic.Int32
	if got, err := GetOrSet(t.Context(), c, "k", value(7, &calls)); got != 7 || err != nil {
		t.Errorf("got %v, %v", got, err)
	}
}

func TestGetOrSet_InvalidateWhileComputing(t *testing.T) {
	c, _ := open(t)
	g := c.Group("g")
	set(t, g, "other", "v", WithTTL(time.Hour)) // so that the group already has a mark
	reading, release := make(chan struct{}), make(chan struct{})
	old := make(chan string, 1)
	go func() {
		v, err := GetOrSet(t.Context(), g, "k", func(context.Context) (string, error) {
			close(reading)
			<-release
			return "old", nil
		})
		if err != nil {
			t.Error(err)
		}
		old <- v
	}()
	<-reading
	if err := g.Invalidate(t.Context()); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	if v, err := GetOrSet(t.Context(), g, "k", value("new", &calls)); v != "new" || err != nil {
		t.Errorf("it joined the old work: %q, %v", v, err)
	}
	close(release)
	if v := <-old; v != "old" {
		t.Errorf("got %q", v)
	}
	wantValue(t, g, "k", "new")

	// And if nobody read in between, the old value is not there either.
	reading, release = make(chan struct{}), make(chan struct{})
	go func() {
		v, _ := GetOrSet(t.Context(), g, "k2", func(context.Context) (string, error) {
			close(reading)
			<-release
			return "old", nil
		})
		old <- v
	}()
	<-reading
	_ = g.Invalidate(t.Context())
	close(release)
	<-old
	wantMissing(t, g, "k2")
}

func TestGetOrSet_RedisDown(t *testing.T) {
	c, log := broken(t)
	for name, s := range map[string]Store{"cache": c, "group": c.Group("g")} {
		var calls atomic.Int32
		if _, err := GetOrSet(t.Context(), s, "k", value(1, &calls)); err == nil || calls.Load() != 0 {
			t.Errorf("%s: got %v after %d calls", name, err, calls.Load())
		}
		errorsBefore := len(log.Entries(logger.ErrorLevel))
		got, err := GetOrSet(t.Context(), s, "k", value(1, &calls), WithSourceOnError())
		if got != 1 || err != nil {
			t.Errorf("%s: got %v, %v", name, got, err)
		}
		if len(log.Entries(logger.ErrorLevel)) != errorsBefore {
			t.Errorf("%s: with an answer it is only a warning: %s", name, log.Text())
		}
	}
	if len(log.Entries(logger.WarningLevel)) != 2 {
		t.Errorf("got %s", log.Text())
	}
}

func TestGetOrSet_CannotSave(t *testing.T) {
	c, log := open(t)
	breakIt := func(context.Context) (int, error) { return 1, c.Client().Close() }
	if got, err := GetOrSet(t.Context(), c, "k", breakIt, WithSourceOnError()); got != 1 || err != nil {
		t.Errorf("got %v, %v", got, err)
	}
	if len(log.Entries(logger.WarningLevel)) != 1 {
		t.Errorf("got %s", log.Text())
	}
	c, _ = open(t)
	breakIt = func(context.Context) (int, error) { return 1, c.Client().Close() }
	if _, err := GetOrSet(t.Context(), c, "k", breakIt); err == nil {
		t.Error("without the option it is an error")
	}
}

func TestGetOrSet_Corrupt(t *testing.T) {
	c, log := open(t)
	for name, s := range map[string]Store{"cache": c, "group": c.Group("g")} {
		_, _ = GetOrSet(t.Context(), s, "k", func(context.Context) (string, error) { return "hunter2", nil })
		var calls atomic.Int32
		got, err := GetOrSet(t.Context(), s, "k", value(user{Name: "ana"}, &calls), WithNX())
		if err != nil || got.Name != "ana" || calls.Load() != 1 {
			t.Errorf("%s: got %v, %v", name, got, err)
		}
		if got, err := Get[user](t.Context(), s, "k"); err != nil || got.Name != "ana" {
			t.Errorf("%s: it was not replaced: %v, %v", name, got, err)
		}
	}
	if len(log.Entries(logger.WarningLevel)) != 2 || len(log.Entries()) != 2 || strings.Contains(log.Text(), "hunter2") {
		t.Errorf("got %s", log.Text())
	}
}

func TestGetOrSet_NX(t *testing.T) {
	c, _ := open(t)
	for name, s := range map[string]interface {
		Store
		Set(ctx context.Context, key string, value any, opts ...SetOption) error
	}{"cache": c, "group": c.Group("g")} {
		got, err := GetOrSet(t.Context(), s, "k", func(ctx context.Context) (string, error) {
			return "mine", s.Set(ctx, "k", "theirs") // another process is faster
		}, WithNX())
		if got != "theirs" || err != nil {
			t.Errorf("%s: got %q, %v", name, got, err)
		}
	}
}

func TestGetOrSet_NXCorrupt(t *testing.T) {
	c, log := open(t)
	for name, s := range map[string]interface {
		Store
		Set(ctx context.Context, key string, value any, opts ...SetOption) error
	}{"cache": c, "group": c.Group("g")} {
		got, err := GetOrSet(t.Context(), s, "k", func(ctx context.Context) (user, error) {
			return user{Name: "ana"}, s.Set(ctx, "k", "hunter2") // another version of the service is faster
		}, WithNX())
		if err != nil || got.Name != "ana" {
			t.Errorf("%s: got %v, %v", name, got, err)
		}
		if theirs, err := Get[string](t.Context(), s, "k"); err != nil || theirs != "hunter2" {
			t.Errorf("%s: it was replaced: %v, %v", name, theirs, err)
		}
	}
	if len(log.Entries(logger.WarningLevel)) != 2 || strings.Contains(log.Text(), "hunter2") {
		t.Errorf("got %s", log.Text())
	}
}

// failAfter makes Redis fail from the moment in which a command with that text ends.
type failAfter struct {
	text   string
	failed *atomic.Bool
}

func (failAfter) DialHook(next goredis.DialHook) goredis.DialHook { return next }

func (h failAfter) ProcessHook(next goredis.ProcessHook) goredis.ProcessHook {
	return func(ctx context.Context, cmd goredis.Cmder) error {
		if h.failed.Load() {
			cmd.SetErr(io.ErrUnexpectedEOF)
			return io.ErrUnexpectedEOF
		}
		err := next(ctx, cmd)
		if strings.Contains(fmt.Sprintf("%s", cmd.Args()), h.text) {
			h.failed.Store(true)
		}
		return err
	}
}

func (failAfter) ProcessPipelineHook(next goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return next
}

func TestGetOrSet_NXCannotReadTheOther(t *testing.T) {
	c, log := open(t)
	var failed atomic.Bool
	c.Client().AddHook(failAfter{"mine", &failed})
	for name, s := range map[string]interface {
		Store
		Set(ctx context.Context, key string, value any, opts ...SetOption) error
	}{"cache": c, "group": c.Group("g")} {
		get := func(key string, opts ...SetOption) (string, error) {
			defer failed.Store(false)
			got, err := GetOrSet(t.Context(), s, key, func(ctx context.Context) (string, error) {
				return "mine", s.Set(ctx, key, "theirs")
			}, append(opts, WithNX())...)
			if !failed.Load() {
				t.Errorf("%s: Redis did not fail", name)
			}
			return got, err
		}
		if _, err := get("a"); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Errorf("%s: without the option it is an error: %v", name, err)
		}
		warnings, failures := len(log.Entries(logger.WarningLevel)), len(log.Entries(logger.ErrorLevel))
		if got, err := get("b", WithSourceOnError()); got != "mine" || err != nil {
			t.Errorf("%s: got %q, %v", name, got, err)
		}
		if len(log.Entries(logger.WarningLevel)) != warnings+1 || len(log.Entries(logger.ErrorLevel)) != failures {
			t.Errorf("%s: want one warning: %s", name, log.Text())
		}
	}
}

func TestGetOrSet_Rejects(t *testing.T) {
	c, _ := open(t)
	var calls atomic.Int32
	try := func(s Store, key string, opts ...SetOption) error {
		_, err := GetOrSet(t.Context(), s, key, value(1, &calls), opts...)
		return err
	}
	for name, err := range map[string]error{
		"no key":           try(c, ""),
		"no group":         try(c.Group(""), "k"),
		"TTL 0":            try(c, "k", WithTTL(0)),
		"XX":               try(c, "k", WithXX()),
		"KEEPTTL":          try(c, "k", WithKeepTTL()),
		"forever in group": try(c.Group("g"), "k", WithPersist()),
		"Set":              c.Set(t.Context(), "k", 1, WithSourceOnError()),
		"Group.Set":        c.Group("g").Set(t.Context(), "k", 1, WithSourceOnError()),
		"AddToSet":         c.AddToSet(t.Context(), "k", []string{"a"}, WithSourceOnError()),
		"AddToSet jitter":  c.AddToSet(t.Context(), "k", []string{"a"}, WithJitter(0.1)),
	} {
		if err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	if calls.Load() != 0 {
		t.Error("a wrong option must be known before doing the work")
	}
}

func TestWithJitter(t *testing.T) {
	low, high := time.Hour, time.Duration(0)
	for range 1000 {
		o, err := newSetOptions(WithJitter(0.1), WithTTL(time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		low, high = min(low, o.ttl), max(high, o.ttl)
	}
	if low < 54*time.Minute || high > time.Hour || high-low < time.Minute {
		t.Errorf("between %s and %s", low, high)
	}
	if o, err := newSetOptions(WithJitter(1), WithTTL(time.Millisecond)); err != nil || o.ttl != time.Millisecond {
		t.Errorf("got %s, %v", o.ttl, err)
	}
	for _, f := range []float64{-0.1, 1.1} {
		if _, err := newSetOptions(WithJitter(f)); err == nil {
			t.Errorf("%v: want an error", f)
		}
	}
}
