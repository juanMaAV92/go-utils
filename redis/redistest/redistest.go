// Package redistest gives each test its own keys in a real Redis.
package redistest

import (
	"context"
	"crypto/rand"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	goredis "github.com/redis/go-redis/v9"
)

// EnvAddr is the variable with the host:port of the server.
const EnvAddr = "TEST_REDIS_ADDR"

// Conn says where the server is and which prefix the keys must have.
type Conn struct {
	Host      string
	Port      int
	KeyPrefix string
}

// Addr returns host:port.
func (c Conn) Addr() string { return net.JoinHostPort(c.Host, strconv.Itoa(c.Port)) }

// New returns a prefix that no other test has, and removes its keys when the test
// ends. Without EnvAddr it skips the test, or fails it if CI is set.
func New(t testing.TB) Conn {
	t.Helper()
	addr := os.Getenv(EnvAddr)
	if addr == "" {
		if os.Getenv("CI") != "" {
			t.Fatalf("redistest: %s is not set", EnvAddr)
		}
		t.Skipf("redistest: %s is not set", EnvAddr)
	}
	host, text, err := net.SplitHostPort(addr)
	port, portErr := strconv.Atoi(text)
	if err != nil || portErr != nil {
		t.Fatalf("redistest: %s is not host:port", EnvAddr)
	}
	c := Conn{Host: host, Port: port, KeyPrefix: "test_" + strings.ToLower(rand.Text())}
	t.Cleanup(func() { clean(t, c) })
	return c
}

func clean(t testing.TB, c Conn) {
	t.Helper()
	// Not the context of the test: it is already cancelled during the cleanup.
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	client := goredis.NewClient(&goredis.Options{Addr: c.Addr()})
	defer func() { _ = client.Close() }()
	keys := client.Scan(ctx, 0, c.KeyPrefix+":*", 1000).Iterator()
	for key := range keys.Vals(ctx) {
		if err := client.Unlink(ctx, key).Err(); err != nil {
			t.Errorf("redistest: %v", err)
			return
		}
	}
	if err := keys.Err(); err != nil {
		t.Errorf("redistest: %v", err)
	}
}
