package web

import (
	stderrors "errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/juanMaAV92/go-utils/internal/logtest"
	"github.com/juanMaAV92/go-utils/logger"
)

func panics(v any) Handler { return func(http.ResponseWriter, *http.Request) error { panic(v) } }

func TestRecover(t *testing.T) {
	log := &logtest.Recorder{}
	m := NewMux(log)
	m.Use(Recover(log))
	m.Handle("GET /", panics("password=hunter2 boom"))
	w := serve(m, "GET", "/", "")
	wantError(t, w, 500, "INTERNAL_ERROR")
	lines := log.Entries()
	if len(lines) != 1 || lines[0].Level != logger.ErrorLevel {
		t.Fatalf("got %s", log.Text())
	}
	text := log.Text()
	if !strings.Contains(text, "boom") || !strings.Contains(text, "middleware_test.go") || strings.Contains(text, "hunter2") {
		t.Errorf("got %s", text)
	}
}

func TestRecover_AbortHandler(t *testing.T) {
	log := &logtest.Recorder{}
	m := NewMux(log)
	m.Use(Recover(log))
	m.Handle("GET /", panics(http.ErrAbortHandler))
	defer func() {
		if v := recover(); v != http.ErrAbortHandler {
			t.Errorf("got %v", v)
		}
		if len(log.Entries()) != 0 {
			t.Errorf("got %s", log.Text())
		}
	}()
	serve(m, "GET", "/", "")
}

func TestRecover_AfterWrite(t *testing.T) {
	log := &logtest.Recorder{}
	m := NewMux(log)
	m.Use(Recover(log))
	m.Handle("GET /", func(w http.ResponseWriter, _ *http.Request) error {
		_, _ = io.WriteString(w, strings.Repeat("a", 10_000))
		panic("boom")
	})
	srv := httptest.NewServer(m)
	defer srv.Close()
	resp, err := http.Get(srv.URL)
	if err == nil {
		_, err = io.ReadAll(resp.Body)
		_ = resp.Body.Close()
	}
	if err == nil {
		t.Error("the client must notice that the response is incomplete")
	}
	if len(log.Entries(logger.ErrorLevel)) != 1 {
		t.Errorf("got %s", log.Text())
	}
}

func TestRequestID(t *testing.T) {
	log := &logtest.Recorder{}
	m := NewMux(log)
	m.Use(RequestID())
	var seen string
	m.Handle("GET /", func(_ http.ResponseWriter, r *http.Request) error {
		seen = RequestIDFrom(r.Context())
		return stderrors.New("boom")
	})
	const name = "X-Request-ID"
	if got := serve(m, "GET", "/", "", name, "abc-123").Header().Get(name); got != "abc-123" || seen != got {
		t.Errorf("got %q and %q", got, seen)
	}
	if f := log.Entries()[0].Fields; f["request_id"] != "abc-123" {
		t.Errorf("got %v", f)
	}
	for _, bad := range []string{"", strings.Repeat("a", 129), "a b", "a\tb", "<x>", "ñ"} {
		got := serve(m, "GET", "/", "", name, bad).Header().Get(name)
		if _, err := uuid.Parse(got); err != nil || seen != got {
			t.Errorf("%q: got %q and %q", bad, got, seen)
		}
	}
	if RequestIDFrom(t.Context()) != "" {
		t.Error("without the middleware there is no id")
	}
}

func accessMux(log logger.Logger, opts ...AccessLogOption) *Mux {
	m := NewMux(log)
	m.Use(RequestID(), AccessLog(log, opts...), Recover(log))
	m.Handle("GET /users/{id}", ok)
	m.Handle("GET /panic", panics("boom"))
	m.Handle("GET /health/live", ok)
	m.Handle("GET /health/ready", func(http.ResponseWriter, *http.Request) error { return stderrors.New("db") })
	return m
}

func TestAccessLog_Fields(t *testing.T) {
	log := &logtest.Recorder{}
	m := accessMux(log)
	w := serve(m, "GET", "/users/7", "", "User-Agent", "test")
	f := log.Entries()[0].Fields
	want := map[string]any{
		"method": "GET", "route": "/users/{id}", "path": "/users/7", "status": 200, "bytes": int64(w.Body.Len()),
		"client_ip": "192.0.2.1", "request_id": w.Header().Get("X-Request-ID"), "user_agent": "test",
	}
	for k, v := range want {
		if f[k] != v {
			t.Errorf("%s: got %v (%T), want %v", k, f[k], f[k], v)
		}
	}
	if d, isFloat := f["duration_ms"].(float64); !isFloat || d < 0 {
		t.Errorf("duration_ms: got %v", f["duration_ms"])
	}

	for path, status := range map[string]int{"/nothing": 404, "/panic": 500} {
		log := &logtest.Recorder{}
		serve(accessMux(log), "GET", path, "")
		lines := accessLines(log)
		if len(lines) != 1 || lines[0].Fields["status"] != status {
			t.Fatalf("%s: got %s", path, log.Text())
		}
		route := map[int]string{404: "unmatched", 500: "/panic"}[status]
		if want := fmt.Sprintf("GET %s %d", route, status); lines[0].Step != "http.server" || lines[0].Message != want || lines[0].Fields["route"] != route {
			t.Errorf("got %+v, want %q", lines[0], want)
		}
	}
}

func accessLines(log *logtest.Recorder) []logtest.Entry {
	return slices.DeleteFunc(log.Entries(), func(e logtest.Entry) bool { return e.Step != "http.server" })
}

func TestAccessLog_Level(t *testing.T) {
	for status, want := range map[int]logger.Level{
		200: logger.InfoLevel, 404: logger.InfoLevel, 500: logger.ErrorLevel, 502: logger.ErrorLevel,
		503: logger.WarningLevel, 504: logger.WarningLevel,
	} {
		log := &logtest.Recorder{}
		m := NewMux(log)
		m.Use(AccessLog(log))
		m.Handle("GET /", func(w http.ResponseWriter, _ *http.Request) error {
			w.WriteHeader(status)
			return nil
		})
		serve(m, "GET", "/", "")
		if lines := accessLines(log); len(lines) != 1 || lines[0].Level != want {
			t.Errorf("%d: got %s, want level %v", status, log.Text(), want)
		}
	}
}

func TestAccessLog_WhenThePanicPassesThrough(t *testing.T) {
	log := &logtest.Recorder{}
	m := NewMux(log)
	m.Use(AccessLog(log))
	m.Handle("GET /", panics("boom"))
	func() {
		defer func() { _ = recover() }()
		serve(m, "GET", "/", "")
	}()
	if lines := log.Entries(); len(lines) != 1 || lines[0].Fields["status"] != 500 {
		t.Errorf("got %s", log.Text())
	}
}

func TestAccessLog_HidesCredentials(t *testing.T) {
	log := &logtest.Recorder{}
	serve(accessMux(log, WithSensitiveKeys("email")), "GET", "/users/7?token=hunter2&email=a@x.com&q=ok", "")
	text := log.Text()
	if strings.Contains(text, "hunter2") || strings.Contains(text, "a@x.com") || !strings.Contains(text, "q=ok") {
		t.Errorf("got %s", text)
	}
}

func TestAccessLog_SensitiveKeysAddUp(t *testing.T) {
	log := &logtest.Recorder{}
	serve(accessMux(log, WithSensitiveKeys("email"), WithSensitiveKeys("phone")), "GET", "/users/7?email=a@x.com&phone=300123&code=hunter2", "")
	for _, secret := range []string{"a@x.com", "300123", "hunter2"} {
		if strings.Contains(log.Text(), secret) {
			t.Errorf("%s is in %s", secret, log.Text())
		}
	}
}

func TestAccessLog_SkipPaths(t *testing.T) {
	log := &logtest.Recorder{}
	m := accessMux(log, SkipPaths("/health/live", "/health/ready"))
	serve(m, "GET", "/health/live", "")
	if len(log.Entries()) != 0 {
		t.Errorf("got %s", log.Text())
	}
	serve(m, "GET", "/health/ready", "")
	if len(accessLines(log)) != 1 {
		t.Errorf("a failure is always logged, got %s", log.Text())
	}
}
