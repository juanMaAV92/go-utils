package web

import (
	"bytes"
	"context"
	stderrors "errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/juanMaAV92/go-utils/errors"
	"github.com/juanMaAV92/go-utils/internal/logtest"
	"github.com/juanMaAV92/go-utils/logger"
)

func failWith(log logger.Logger, err error) *Mux {
	m := NewMux(log)
	m.Handle("GET /", func(http.ResponseWriter, *http.Request) error { return err })
	return m
}

func TestWriteError_Table(t *testing.T) {
	var typedNil *errors.ErrorResponse
	for name, c := range map[string]struct {
		err    error
		status int
		code   string
	}{
		"wrapped":        {fmt.Errorf("find user: %w", errors.ErrNotFound()), 404, "NOT_FOUND"},
		"custom":         {errors.New(409, "TAKEN", []string{"x"}), 409, "TAKEN"},
		"unknown":        {stderrors.New("db: password=abc"), 500, "INTERNAL_ERROR"},
		"with cause":     {errors.ErrBadGateway().WithCause(stderrors.New("password=abc")), 502, "BAD_GATEWAY"},
		"too large":      {fmt.Errorf("read: %w", &http.MaxBytesError{Limit: 5}), 413, "REQUEST_ENTITY_TOO_LARGE"},
		"invalid status": {errors.New(0, "X", nil), 500, "INTERNAL_ERROR"},
		"typed nil":      {typedNil, 500, "INTERNAL_ERROR"},
	} {
		t.Run(name, func(t *testing.T) {
			w := serve(failWith(&logtest.Recorder{}, c.err), "GET", "/", "")
			wantError(t, w, c.status, c.code)
			if strings.Contains(w.Body.String(), "abc") {
				t.Errorf("the cause reached the client: %s", w.Body)
			}
			if w.Header().Get("Cache-Control") != "no-store" {
				t.Error("an error must not be cached")
			}
		})
	}
}

func TestWriteError_LogsCause(t *testing.T) {
	log := &logtest.Recorder{}
	serve(failWith(log, stderrors.New("dial db: refused, password=abc")), "GET", "/x?token=abc", "")
	lines := log.Entries()
	if len(lines) != 1 || lines[0].Level != logger.ErrorLevel {
		t.Fatalf("got %+v", lines)
	}
	f := lines[0].Fields
	if !strings.Contains(fmt.Sprint(f["error"]), "dial db: refused") || f["path"] != "/x" || f["route"] != "/" || f["status"] != 500 {
		t.Errorf("got %+v", f)
	}
	if strings.Contains(log.Text(), "abc") {
		t.Errorf("a credential was logged: %s", log.Text())
	}

	log = &logtest.Recorder{}
	serve(failWith(log, errors.ErrNotFound()), "GET", "/", "")
	serve(failWith(log, nil), "GET", "/", "")
	if n := len(log.Entries()); n != 0 {
		t.Errorf("a 4xx or no error must not log, got %d lines", n)
	}
}

// A 503 or a 504 is expected when there is too much load or another service fails: it must not
// look like a bug of this one.
func TestWriteError_Level(t *testing.T) {
	for status, want := range map[int]logger.Level{500: logger.ErrorLevel, 502: logger.ErrorLevel, 503: logger.WarningLevel, 504: logger.WarningLevel} {
		log := &logtest.Recorder{}
		serve(failWith(log, errors.FromStatus(status)), "GET", "/", "")
		if lines := log.Entries(); len(lines) != 1 || lines[0].Level != want {
			t.Errorf("%d: got %+v", status, lines)
		}
	}
}

func TestWriteError_WithoutLogger(t *testing.T) {
	var buf bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	defer slog.SetDefault(old)
	serve(failWith(nil, stderrors.New("boom")), "GET", "/", "")
	if !strings.Contains(buf.String(), "boom") {
		t.Errorf("a 5xx must never be lost, got %q", buf.String())
	}
}

func TestHandler_ErrorAfterWrite(t *testing.T) {
	log := &logtest.Recorder{}
	m := NewMux(log)
	var fails error
	m.Handle("GET /", func(w http.ResponseWriter, _ *http.Request) error {
		_, _ = io.WriteString(w, `{"a":1}`)
		return fails
	})
	for i, err := range []error{stderrors.New("boom"), errors.ErrConflict("taken")} {
		fails = err
		w := serve(m, "GET", "/", "")
		if w.Code != 200 || w.Body.String() != `{"a":1}` {
			t.Errorf("got %d %s", w.Code, w.Body)
		}
		if len(log.Entries(logger.ErrorLevel)) != i+1 {
			t.Errorf("%v is lost: %s", err, log.Text())
		}
	}
}

func TestHandler_ClientGone(t *testing.T) {
	log := &logtest.Recorder{}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	serveContext(ctx, failWith(log, fmt.Errorf("query: %w", context.Canceled)), "GET", "/")
	if len(log.Entries()) != 1 || len(log.Entries(logger.WarningLevel)) != 1 {
		t.Errorf("got %s", log.Text())
	}
}

func TestWriteError_DropsHeadersOfTheFailedResponse(t *testing.T) {
	described := []string{"Content-Encoding", "Content-Disposition", "Content-Language", "Content-Range", "Accept-Ranges"}
	m := NewMux(&logtest.Recorder{})
	m.Handle("GET /", func(w http.ResponseWriter, _ *http.Request) error {
		w.Header().Set("Content-Length", "999")
		w.Header().Set("ETag", `"x"`)
		for _, name := range described {
			w.Header().Set(name, "x")
		}
		return errors.ErrNotFound()
	})
	h := serve(m, "GET", "/", "").Header()
	if h.Get("Content-Length") == "999" || h.Get("ETag") != "" {
		t.Errorf("got %v", h)
	}
	for _, name := range described {
		if h.Get(name) != "" {
			t.Errorf("%s is still there", name)
		}
	}
}
