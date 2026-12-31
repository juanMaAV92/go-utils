package redis

import (
	"bytes"
	"context"
	"net"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/juanMaAV92/go-utils/internal/logtest"
	"github.com/juanMaAV92/go-utils/redis/redistest"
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

// losesReply puts a proxy in front of Redis. It closes the connection instead of
// passing on the first reply to a command that contains word.
func losesReply(t testing.TB, cfg *Config, word string) {
	t.Helper()
	target := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	l := listen(t)
	cfg.Host, cfg.Port = split(t, l)
	var lost atomic.Bool
	go func() {
		for {
			client, err := l.Accept()
			if err != nil {
				return
			}
			server, err := net.Dial("tcp", target)
			if err != nil {
				_ = client.Close()
				return
			}
			var lose atomic.Bool
			go func() {
				defer func() { _ = server.Close() }()
				b := make([]byte, 64<<10)
				for {
					n, err := client.Read(b)
					if err != nil {
						return
					}
					if bytes.Contains(bytes.ToLower(b[:n]), []byte(word)) && lost.CompareAndSwap(false, true) {
						lose.Store(true)
					}
					if _, err := server.Write(b[:n]); err != nil {
						return
					}
				}
			}()
			go func() {
				defer func() { _ = client.Close() }()
				b := make([]byte, 64<<10)
				for {
					n, err := server.Read(b)
					if err != nil || lose.Load() {
						return
					}
					if _, err := client.Write(b[:n]); err != nil {
						return
					}
				}
			}()
		}
	}()
}
