package sessions

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/juanMaAV92/go-utils/internal/logtest"
	"github.com/juanMaAV92/go-utils/redis"
	"github.com/juanMaAV92/go-utils/redis/redistest"
	goredis "github.com/redis/go-redis/v9"
)

type data struct {
	Role string
	At   time.Time
}

func connect(t *testing.T, conn redistest.Conn) *redis.Cache {
	t.Helper()
	c, err := redis.New(t.Context(), redis.Config{Host: conn.Host, Port: conn.Port, KeyPrefix: conn.KeyPrefix}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	return c
}

func open(t *testing.T, opts ...Option) (*Store, *redis.Cache) {
	t.Helper()
	c := connect(t, redistest.New(t))
	s, err := New(c, opts...)
	if err != nil {
		t.Fatal(err)
	}
	return s, c
}

func create(t *testing.T, s *Store, user string) string {
	t.Helper()
	id, err := s.Create(t.Context(), user, data{Role: "admin"})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func active(t *testing.T, s *Store, id string) bool {
	t.Helper()
	_, err := Get[data](t.Context(), s, id)
	if err != nil && !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	return err == nil
}

func TestCreateGet(t *testing.T) {
	s, c := open(t)
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	id, err := s.Create(t.Context(), "ana:1", data{"admin", at})
	if err != nil {
		t.Fatal(err)
	}
	now, err := c.Client().Time(t.Context()).Result()
	if err != nil {
		t.Fatal(err)
	}
	got, err := Get[data](t.Context(), s, id)
	if err != nil {
		t.Fatal(err)
	}
	if got.UserID != "ana:1" || got.Data != (data{"admin", at}) || got.PublicID == "" {
		t.Errorf("got %+v", got)
	}
	if age := now.Sub(got.CreatedAt); age < 0 || age > time.Minute {
		t.Errorf("created %s ago", age)
	}
	if left := got.ExpiresAt.Sub(got.CreatedAt); left < 30*time.Minute-time.Second || left > 30*time.Minute {
		t.Errorf("it lasts %s", left)
	}
	if other := create(t, s, "ana:1"); other == id || len(other) != 43 {
		t.Errorf("got %q", other)
	}
	if _, err := s.Create(t.Context(), "", data{}); err == nil {
		t.Error("want an error without a user")
	}
	if _, err := s.Create(t.Context(), "ana", make(chan int)); err == nil {
		t.Error("want an error with data that is not JSON")
	}
}

func TestRedis_NeverStoresTheID(t *testing.T) {
	s, c := open(t)
	id := create(t, s, "ana")
	got, err := Get[data](t.Context(), s, id)
	if err != nil {
		t.Fatal(err)
	}
	if active(t, s, got.PublicID) {
		t.Error("the public id must not let anyone in")
	}
	keys := c.Client().Keys(t.Context(), c.Key("*")).Val()
	if len(keys) != 2 {
		t.Fatalf("got %v", keys)
	}
	for _, k := range keys {
		dump := c.Client().HGetAll(t.Context(), k).String() + c.Client().ZRange(t.Context(), k, 0, -1).String()
		if strings.Contains(k+dump, id) {
			t.Errorf("the id is in %s %s", k, dump)
		}
	}
}

func TestInvalidID(t *testing.T) {
	s, _ := open(t)
	if active(t, s, strings.Repeat("A", 43)) {
		t.Error("nobody created it")
	}
	down, c := open(t)
	_ = c.Close(t.Context())
	for name, id := range map[string]string{
		"empty": "", "short": "abc", "long": strings.Repeat("A", 1<<20), "strange": strings.Repeat("ñ*\x00\n", 10), "almost": strings.Repeat("*", 43),
	} {
		// With Redis closed, only an id that is not asked for can give ErrNotFound.
		if _, err := Get[data](t.Context(), down, id); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: got %v", name, err)
		}
		if err := down.Touch(t.Context(), id); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: got %v", name, err)
		}
		if err := down.Revoke(t.Context(), id); err != nil {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func ttl(t *testing.T, c *redis.Cache, key string) time.Duration {
	t.Helper()
	return c.Client().PTTL(t.Context(), key).Val()
}

func TestTouch(t *testing.T) {
	s, c := open(t, WithIdleTimeout(time.Hour), WithMaxLifetime(10*time.Hour))
	id := create(t, s, "ana")
	key := s.sessionKey(publicID(id))
	c.Client().PExpire(t.Context(), key, time.Minute)
	if err := s.Touch(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if left := ttl(t, c, key); left < 59*time.Minute {
		t.Errorf("%s left", left)
	}
	// Only ten minutes to the end of its life.
	c.Client().HSet(t.Context(), key, "end", time.Now().Add(10*time.Minute).UnixMilli())
	if err := s.Touch(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if left := ttl(t, c, key); left > 11*time.Minute {
		t.Errorf("%s left", left)
	}
	got, err := Get[data](t.Context(), s, id)
	if err != nil || time.Until(got.ExpiresAt) > 11*time.Minute {
		t.Errorf("got %+v, %v", got, err)
	}
	if err := s.Revoke(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	if err := s.Touch(t.Context(), id); !errors.Is(err, ErrNotFound) || active(t, s, id) {
		t.Errorf("a closed session came back: %v", err)
	}
}

func TestTouch_Expired(t *testing.T) {
	s, c := open(t, WithIdleTimeout(time.Millisecond))
	id := create(t, s, "ana")
	for limit := time.Now().Add(20 * time.Second); c.Client().Exists(t.Context(), s.sessionKey(publicID(id))).Val() != 0; {
		if time.Now().After(limit) {
			t.Fatal("it never expired")
		}
		time.Sleep(time.Millisecond)
	}
	if err := s.Touch(t.Context(), id); !errors.Is(err, ErrNotFound) || active(t, s, id) {
		t.Errorf("got %v", err)
	}
}

func members(t *testing.T, s *Store, c *redis.Cache, user string) []string {
	t.Helper()
	return c.Client().ZRange(t.Context(), s.userKey(user), 0, -1).Val()
}

func TestRevoke(t *testing.T) {
	s, c := open(t)
	id, other := create(t, s, "ana"), create(t, s, "ana")
	for range 2 {
		if err := s.Revoke(t.Context(), id); err != nil {
			t.Fatal(err)
		}
	}
	if active(t, s, id) || !active(t, s, other) {
		t.Error("only one must be closed")
	}
	if got := members(t, s, c, "ana"); len(got) != 1 || got[0] != publicID(other) {
		t.Errorf("got %v", got)
	}
}

func TestGet_WithoutIndex(t *testing.T) {
	s, c := open(t)
	id := create(t, s, "ana")
	if n := c.Client().Del(t.Context(), s.userKey("ana")).Val(); n != 1 { // as an eviction does
		t.Fatal("there was no index")
	}
	if active(t, s, id) {
		t.Error("RevokeAll could not close it, so it must not be good")
	}
	if err := s.Touch(t.Context(), id); !errors.Is(err, ErrNotFound) {
		t.Errorf("got %v", err)
	}
	create(t, s, "ana")
	if active(t, s, id) {
		t.Error("a new session must not bring back the lost one")
	}
}

func TestIndex_DropsExpired(t *testing.T) {
	s, c := open(t)
	old := publicID(create(t, s, "ana"))
	c.Client().Del(t.Context(), s.sessionKey(old))
	c.Client().ZAdd(t.Context(), s.userKey("ana"), goredis.Z{Score: 1, Member: old})
	create(t, s, "ana")
	if got := members(t, s, c, "ana"); len(got) != 1 {
		t.Errorf("got %v", got)
	}
	if left := ttl(t, c, s.userKey("ana")); left < 11*time.Hour || left > 12*time.Hour {
		t.Errorf("the index has %s left", left)
	}
}

func TestIndex_OutlivesItsSessions(t *testing.T) {
	conn := redistest.New(t)
	c := connect(t, conn)
	long, err := New(c, WithMaxLifetime(100*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	short, err := New(c, WithMaxLifetime(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	create(t, long, "ana")
	create(t, short, "ana")
	if left := ttl(t, c, long.userKey("ana")); left < 99*time.Hour {
		t.Errorf("the index has %s left", left)
	}
}

func TestGet_OtherData(t *testing.T) {
	s, _ := open(t)
	id, err := s.Create(t.Context(), "ana", map[string]string{"At": "hunter2"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = Get[data](t.Context(), s, id)
	if !errors.Is(err, redis.ErrCorrupt) || strings.Contains(err.Error(), "hunter2") {
		t.Errorf("got %v", err)
	}
}

func TestNew_Options(t *testing.T) {
	c := connect(t, redistest.New(t))
	for name, opt := range map[string]Option{
		"idle":     WithIdleTimeout(0),
		"lifetime": WithMaxLifetime(-1),
		"shorter":  WithMaxLifetime(time.Minute),
		"max":      WithMaxPerUser(0),
		"prefix":   WithPrefix(""),
	} {
		if _, err := New(c, opt); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
	if _, err := New(nil); err == nil {
		t.Error("want an error without a cache")
	}
	a, err := New(c, WithPrefix("a"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := New(c, WithPrefix("b"))
	if err != nil {
		t.Fatal(err)
	}
	if active(t, b, create(t, a, "ana")) {
		t.Error("stores with another prefix must not share sessions")
	}
}

func TestErrors_HideTheID(t *testing.T) {
	log := &logtest.Recorder{}
	s, c := open(t, WithLogger(log))
	id := create(t, s, "ana@x.com")
	_ = c.Close(t.Context())
	_, getErr := Get[data](t.Context(), s, id)
	_, createErr := s.Create(t.Context(), "ana@x.com", data{})
	for _, err := range []error{getErr, createErr, s.Touch(t.Context(), id), s.Revoke(t.Context(), id)} {
		if err == nil || errors.Is(err, ErrNotFound) {
			t.Errorf("Redis is down: got %v", err)
			continue
		}
		if text := err.Error() + log.Text(); strings.Contains(text, id) || strings.Contains(text, "ana@") {
			t.Errorf("got %s", text)
		}
	}
}
