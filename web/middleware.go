package web

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/juanMaAV92/go-utils/logger"
	"github.com/juanMaAV92/go-utils/redact"
)

// Recover turns a panic into a 500 and logs it with its stack. If the response had
// already started it cuts the connection, so the client does not take it as complete.
func Recover(log logger.Logger) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w, r = withState(w, r)
			defer func() {
				v := recover()
				if v == nil {
					return
				}
				if v == http.ErrAbortHandler { // net/http uses it to cut on purpose
					panic(v)
				}
				started := stateOf(r.Context()).w.status != 0
				writeError(w, r, log, fmt.Errorf("panic: %v", v), "stack", redactor.String(string(debug.Stack())))
				if started {
					panic(http.ErrAbortHandler)
				}
			}()
			next.ServeHTTP(w, r)
		})
	}
}

const requestIDHeader = "X-Request-ID"

// RequestID keeps the X-Request-ID of the request, or creates one, and returns it
// in the response.
func RequestID() Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w, r = withState(w, r)
			id := r.Header.Get(requestIDHeader)
			if !validRequestID(id) {
				id = uuid.NewString()
			}
			stateOf(r.Context()).requestID = id
			w.Header().Set(requestIDHeader, id)
			next.ServeHTTP(w, r)
		})
	}
}

// RequestIDFrom returns the id set by RequestID, or "".
func RequestIDFrom(ctx context.Context) string {
	if s := stateOf(ctx); s != nil {
		return s.requestID
	}
	return ""
}

func validRequestID(id string) bool {
	if id == "" || len(id) > 128 {
		return false
	}
	for i := range len(id) {
		c := id[i]
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '.' && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

type accessLog struct {
	skip      []string
	sensitive []string
	redactor  *redact.Redactor
}

// AccessLogOption configures AccessLog.
type AccessLogOption func(*accessLog)

// SkipPaths leaves out the requests to these paths, such as health checks, unless
// they fail with a 5xx.
func SkipPaths(paths ...string) AccessLogOption {
	return func(a *accessLog) { a.skip = append(a.skip, paths...) }
}

// WithSensitiveKeys hides more query parameters, besides redact.DefaultKeys.
func WithSensitiveKeys(keys ...string) AccessLogOption {
	return func(a *accessLog) { a.sensitive = append(a.sensitive, keys...) }
}

// AccessLog writes one line per request: Error for a 5xx, Warning for a 503 or a 504,
// as WriteError does, and Info for the rest. Put it before Recover.
func AccessLog(log logger.Logger, opts ...AccessLogOption) Middleware {
	a := &accessLog{}
	for _, opt := range opts {
		opt(a)
	}
	a.redactor = redact.New(a.sensitive...)
	return func(next http.Handler) http.Handler {
		if log == nil {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w, r = withState(w, r)
			start := time.Now()
			returned := false
			defer func() { a.write(log, r, time.Since(start), returned) }()
			next.ServeHTTP(w, r)
			returned = true
		})
	}
}

func (a *accessLog) write(log logger.Logger, r *http.Request, took time.Duration, returned bool) {
	s := stateOf(r.Context())
	status := s.finalStatus(returned)
	if status < 500 && slices.Contains(a.skip, r.URL.Path) {
		return
	}
	route := cmp.Or(s.path(), "unmatched")
	args := []any{
		"method", r.Method, "route", route, "path", a.redactor.URL(r.URL.Path), "status", status,
		"bytes", s.w.bytes, "duration_ms", float64(took.Microseconds()) / 1000, "client_ip", ClientIP(r).String(),
	}
	if r.URL.RawQuery != "" {
		args = append(args, "query", a.redactor.URL("?"+r.URL.RawQuery))
	}
	if s.requestID != "" {
		args = append(args, "request_id", s.requestID)
	}
	if ua := r.UserAgent(); ua != "" {
		args = append(args, "user_agent", ua)
	}
	write := log.Info
	switch {
	case overloaded(status):
		write = log.Warning
	case status >= 500:
		write = log.Error
	}
	write(r.Context(), "http.server", fmt.Sprintf("%s %s %d", r.Method, route, status), args...)
}

// path returns the route without its method, such as "/users/{id}", or "".
func (s *state) path() string {
	return s.route[max(strings.IndexByte(s.route, '/'), 0):]
}

// finalStatus returns the status of the request once its handler has ended, or has
// panicked.
func (s *state) finalStatus(returned bool) int {
	switch {
	case s.status != 0:
		return s.status
	case s.w.status != 0:
		return s.w.status
	case !returned:
		return http.StatusInternalServerError
	}
	return http.StatusOK // net/http sends it when the handler writes nothing
}
