package awstest

import (
	"net"
	"regexp"
	"testing"
	"time"
)

func TestEndpoint_CI(t *testing.T) {
	for name, tc := range map[string]struct {
		address, ci string
		want        outcome
	}{
		"set":   {"http://localhost:4566", "", use},
		"local": {"", "", skip},
		"in CI": {"", "true", fail},
		"both":  {"http://localhost:4566", "true", use},
	} {
		if got := decide(tc.address, tc.ci); got != tc.want {
			t.Errorf("%s: got %v", name, got)
		}
	}
}

func TestName_Unique(t *testing.T) {
	a, b := Name(t), Name(t)
	valid := regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$`)
	if a == b || !valid.MatchString(a) || !valid.MatchString(b) {
		t.Errorf("got %q and %q", a, b)
	}
}

func TestSilent(t *testing.T) {
	conn, err := net.Dial("tcp", Silent(t)[len("http://"):])
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.Write([]byte("GET / HTTP/1.1\r\nHost: x\r\n\r\n")); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
	n, err := conn.Read(make([]byte, 1))
	if e, ok := err.(net.Error); n != 0 || !ok || !e.Timeout() {
		t.Errorf("it answered: %d, %v", n, err)
	}
}
