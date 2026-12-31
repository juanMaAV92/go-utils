package sessions

import (
	"context"
	"errors"
	"net"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/juanMaAV92/go-utils/internal/logtest"
	"github.com/juanMaAV92/go-utils/logger"
	"github.com/juanMaAV92/go-utils/redis"
	"github.com/juanMaAV92/go-utils/redis/redistest"
	goredis "github.com/redis/go-redis/v9"
)

func list(t *testing.T, s *Store, user string) []string {
	t.Helper()
	all, err := List[data](t.Context(), s, user)
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, len(all))
	for i, one := range all {
		ids[i] = one.PublicID
	}
	return ids
}

func TestList(t *testing.T) {
	log := &logtest.Recorder{}
	s, c := open(t, WithLogger(log))
	if got, err := List[data](t.Context(), s, "ana"); got == nil || len(got) != 0 || err != nil {
		t.Errorf("got %v, %v", got, err)
	}
	first, closed, expired, last := create(t, s, "ana"), create(t, s, "ana"), create(t, s, "ana"), create(t, s, "ana")
	create(t, s, "bob")
	_ = s.Revoke(t.Context(), closed)
	c.Client().Del(t.Context(), s.sessionKey(publicID(expired)))
	if got := list(t, s, "ana"); !slices.Equal(got, []string{publicID(last), publicID(first)}) {
		t.Errorf("got %v", got)
	}
	all, _ := List[data](t.Context(), s, "ana")
	one, err := Get[data](t.Context(), s, last)
	if err != nil || all[0] != one || one.Data.Role != "admin" {
		t.Errorf("got %+v, want %+v", all[0], one)
	}

	if _, err := s.Create(t.Context(), "ana", map[string]string{"At": "hunter2"}); err != nil {
		t.Fatal(err)
	}
	all, err = List[data](t.Context(), s, "ana")
	if err != nil || len(all) != 3 || all[0].PublicID == "" || all[0].Data != (data{}) {
		t.Errorf("got %+v, %v", all, err)
	}
	if len(log.Entries(logger.WarningLevel)) != 1 || strings.Contains(log.Text(), "hunter2") {
		t.Errorf("got %s", log.Text())
	}
}

func TestRevokeListed(t *testing.T) {
	s, _ := open(t)
	mine, other := create(t, s, "ana"), create(t, s, "bob")
	for name, id := range map[string]string{"of another": publicID(other), "unknown": publicID("x"), "empty": "", "strange": "*", "secret": mine} {
		if err := s.RevokeListed(t.Context(), "ana", id); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	if !active(t, s, other) || !active(t, s, mine) {
		t.Fatal("nothing had to be closed")
	}
	if err := s.RevokeListed(t.Context(), "ana", publicID(mine)); err != nil || active(t, s, mine) {
		t.Errorf("got %v", err)
	}
	if got := list(t, s, "ana"); len(got) != 0 {
		t.Errorf("got %v", got)
	}
}

func TestRevokeAll(t *testing.T) {
	s, c := open(t)
	a, b, expired, other := create(t, s, "ana"), create(t, s, "ana"), create(t, s, "ana"), create(t, s, "bob")
	c.Client().Del(t.Context(), s.sessionKey(publicID(expired)))
	if n, err := s.RevokeAll(t.Context(), "ana"); n != 2 || err != nil {
		t.Errorf("got %d, %v", n, err)
	}
	if active(t, s, a) || active(t, s, b) || !active(t, s, other) {
		t.Error("it must close those of ana and no more")
	}
	if n, err := s.RevokeAll(t.Context(), "ana"); n != 0 || err != nil {
		t.Errorf("got %d, %v", n, err)
	}
	if _, err := s.RevokeAll(t.Context(), ""); err == nil {
		t.Error("want an error without a user")
	}
}

// droppedReply closes the connection the first time that Redis answers to a script.
type droppedReply struct {
	net.Conn
	armed *atomic.Bool
	sent  bool
}

func (c *droppedReply) Write(b []byte) (int, error) {
	if strings.Contains(string(b), "evalsha") && c.armed.CompareAndSwap(true, false) {
		c.sent = true
	}
	return c.Conn.Write(b)
}

func (c *droppedReply) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if err == nil && c.sent {
		_ = c.Close()
		return 0, net.ErrClosed
	}
	return n, err
}

func TestRevokeAll_LostReply(t *testing.T) {
	conn := redistest.New(t)
	direct := connect(t, conn)
	var armed atomic.Bool
	c, err := redis.New(t.Context(), redis.Config{Host: conn.Host, Port: conn.Port, KeyPrefix: conn.KeyPrefix}, nil,
		redis.WithClientOptions(func(o *goredis.Options) {
			o.Dialer = func(ctx context.Context, network, _ string) (net.Conn, error) {
				inner, err := (&net.Dialer{}).DialContext(ctx, network, net.JoinHostPort(conn.Host, strconv.Itoa(conn.Port)))
				return &droppedReply{Conn: inner, armed: &armed}, err
			}
		}))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close(t.Context()) }()
	s, err := New(c)
	if err != nil {
		t.Fatal(err)
	}
	if err := revokeAllScript.Load(t.Context(), direct.Client()).Err(); err != nil {
		t.Fatal(err)
	}
	id := create(t, s, "ana")
	armed.Store(true)
	if n, err := s.RevokeAll(t.Context(), "ana"); err == nil {
		t.Errorf("it must not say that it closed %d", n)
	}
	if armed.Load() {
		t.Fatal("no reply was lost")
	}
	if active(t, s, id) {
		t.Error("it was applied")
	}
}

func TestRevokeAll_WhileCreating(t *testing.T) {
	s, _ := open(t)
	const logins = 50
	for round := range 20 {
		user := strconv.Itoa(round)
		ids := make([]string, logins)
		var closed int
		var wg sync.WaitGroup
		for i := range ids {
			wg.Go(func() {
				id, err := s.Create(t.Context(), user, data{})
				if err != nil {
					t.Error(err)
				}
				ids[i] = id
			})
		}
		wg.Go(func() {
			n, err := s.RevokeAll(t.Context(), user)
			if err != nil {
				t.Error(err)
			}
			closed = n
		})
		wg.Wait()
		listed := list(t, s, user)
		open := 0
		for _, id := range ids {
			good := active(t, s, id)
			if good != slices.Contains(listed, publicID(id)) {
				t.Errorf("round %d: open %v, but the list says the opposite", round, good)
			}
			if good {
				open++
			}
		}
		if open+closed != logins {
			t.Errorf("round %d: %d open and %d closed", round, open, closed)
		}
	}
}

func TestMaxPerUser(t *testing.T) {
	s, _ := open(t, WithMaxPerUser(3))
	other := create(t, s, "bob")
	var ids []string
	for range 6 {
		ids = append(ids, create(t, s, "ana"))
	}
	for i, id := range ids {
		if active(t, s, id) != (i >= 3) {
			t.Errorf("session %d: the last three must be open", i)
		}
	}
	var wg sync.WaitGroup
	for range 30 {
		wg.Go(func() {
			if _, err := s.Create(t.Context(), "ana", data{}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if got := list(t, s, "ana"); len(got) != 3 {
		t.Errorf("%d open", len(got))
	}
	if !active(t, s, other) {
		t.Error("the maximum is for each user")
	}
}

func TestTouch_WhileRevoking(t *testing.T) {
	s, c := open(t)
	for range 50 {
		id := create(t, s, "ana")
		var wg sync.WaitGroup
		for range 4 {
			wg.Go(func() {
				if err := s.Touch(t.Context(), id); err != nil && !errors.Is(err, ErrNotFound) {
					t.Error(err)
				}
			})
		}
		wg.Go(func() {
			if err := s.Revoke(t.Context(), id); err != nil {
				t.Error(err)
			}
		})
		wg.Wait()
		if active(t, s, id) || c.Client().Exists(t.Context(), s.sessionKey(publicID(id)), s.userKey("ana")).Val() != 0 {
			t.Fatal("a closed session came back")
		}
	}
}
