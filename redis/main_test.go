package redis

import (
	"context"
	"net"
	"strconv"
	"testing"

	"github.com/juanMaAV92/go-utils/internal/logtest"
	"github.com/juanMaAV92/go-utils/internal/lostreply"
	"github.com/juanMaAV92/go-utils/redis/redistest"
	goredis "github.com/redis/go-redis/v9"
)

func testConfig(t testing.TB) Config {
	t.Helper()
	c := redistest.New(t)
	return Config{Host: c.Host, Port: c.Port, KeyPrefix: c.KeyPrefix}
}

// open returns a Cache with keys of its own.
func open(t testing.TB, change ...func(*Config)) (*Cache, *logtest.Recorder) {
	t.Helper()
	cfg := testConfig(t)
	for _, fn := range change {
		fn(&cfg)
	}
	log := &logtest.Recorder{}
	c, err := New(t.Context(), cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	return c, log
}

// broken returns a Cache whose server is not there.
func broken(t testing.TB) (*Cache, *logtest.Recorder) {
	t.Helper()
	l := listen(t)
	host, port := split(t, l)
	_ = l.Close()
	log := &logtest.Recorder{}
	c, err := newCache(Config{Host: host, Port: port}.withDefaults(), log, options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	return c, log
}

func listen(t testing.TB) net.Listener {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = l.Close() })
	return l
}

func split(t testing.TB, l net.Listener) (string, int) {
	t.Helper()
	host, text, err := net.SplitHostPort(l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(text)
	if err != nil {
		t.Fatal(err)
	}
	return host, port
}

// lossy is a Cache of cfg through a Dialer that loses an answer once it is armed.
func lossy(t testing.TB, cfg Config, word string) (*Cache, *lostreply.Dialer) {
	t.Helper()
	d := &lostreply.Dialer{Addr: cfg.addr(), Word: word}
	c, err := New(t.Context(), cfg, &logtest.Recorder{}, WithClientOptions(func(o *goredis.Options) { o.Dialer = d.Dial }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	return c, d
}
