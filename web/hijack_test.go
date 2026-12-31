package web

import (
	"bufio"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestResponseWriter_Hijack(t *testing.T) {
	status := make(chan int, 1)
	m := NewMux(nil)
	m.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r)
			status <- stateOf(r.Context()).finalStatus(true)
		})
	}, Recover(nil))
	m.Handle("GET /ws", func(w http.ResponseWriter, _ *http.Request) error {
		h, ok := w.(http.Hijacker)
		if !ok {
			return errors.New("w must be a Hijacker")
		}
		conn, rw, err := h.Hijack()
		if err != nil {
			return err
		}
		defer func() { _ = conn.Close() }()
		_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: echo\r\n\r\n")
		_ = rw.Flush()
		line, _ := rw.ReadString('\n')
		_, _ = rw.WriteString(line)
		_ = rw.Flush()
		return errors.New("after the hijack") // must not be written to the connection
	})
	srv := httptest.NewServer(m)
	defer srv.Close()

	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	_, _ = io.WriteString(conn, "GET /ws HTTP/1.1\r\nHost: x\r\nConnection: Upgrade\r\nUpgrade: echo\r\n\r\n")
	br := bufio.NewReader(conn)
	res, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("got %d", res.StatusCode)
	}
	_, _ = io.WriteString(conn, "hello\n")
	if rest, err := io.ReadAll(br); err != nil || string(rest) != "hello\n" {
		t.Errorf("got %q, %v", rest, err)
	}
	if got := <-status; got != http.StatusSwitchingProtocols {
		t.Errorf("status for logs and traces: got %d", got)
	}
}

func TestResponseWriter_HijackNotSupported(t *testing.T) {
	m := NewMux(nil)
	m.Handle("GET /", func(w http.ResponseWriter, _ *http.Request) error {
		h, ok := w.(http.Hijacker)
		if !ok {
			t.Error("w must be a Hijacker")
			return nil
		}
		_, _, err := h.Hijack()
		if !errors.Is(err, http.ErrNotSupported) {
			t.Errorf("got %v", err)
		}
		return err
	})
	// The response has not started, so the error can still be answered.
	wantError(t, serve(m, "GET", "/", ""), 500, "INTERNAL_ERROR")
}
