package web

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func tag(name string) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Add("X-Order", name)
			next.ServeHTTP(w, r)
		})
	}
}

func TestMux_Routes(t *testing.T) {
	m := NewMux(nil)
	m.Use(tag("a"), tag("b"))
	m.Handle("GET /users/{id}", func(w http.ResponseWriter, r *http.Request) error {
		return JSON(w, http.StatusOK, r.PathValue("id"))
	}, tag("route"), tag("inner"))
	m.Handle("GET /plain", ok)
	m.HandleHTTP("GET /std", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "std") }))
	m.Use(tag("c")) // after the routes also counts

	w := serve(m, "GET", "/users/7", "")
	if w.Code != 200 || w.Body.String() != `"7"` {
		t.Errorf("got %d %s", w.Code, w.Body)
	}
	if got := strings.Join(w.Header().Values("X-Order"), " "); got != "a b c route inner" {
		t.Errorf("order: %s", got)
	}
	if got := strings.Join(serve(m, "GET", "/plain", "").Header().Values("X-Order"), " "); got != "a b c" {
		t.Errorf("order: %s", got)
	}
	if w := serve(m, "GET", "/std", ""); w.Body.String() != "std" {
		t.Errorf("got %s", w.Body)
	}
}

func TestMux_NotFoundAndMethod(t *testing.T) {
	m := NewMux(nil)
	m.Use(tag("a"))
	m.Handle("GET /users/{id}", ok)
	m.Handle("GET /dir/", ok)

	w := serve(m, "GET", "/nothing", "")
	wantError(t, w, 404, "NOT_FOUND")
	if w.Header().Get("X-Order") != "a" {
		t.Error("middlewares must also see a 404")
	}
	w = serve(m, "DELETE", "/users/7", "")
	wantError(t, w, 405, "METHOD_NOT_ALLOWED")
	if got := w.Header().Get("Allow"); got != "GET, HEAD" {
		t.Errorf("Allow: %q", got)
	}
	for from, to := range map[string]string{"/users//7": "/users/7", "/dir": "/dir/"} {
		if w := serve(m, "GET", from, ""); w.Code/100 != 3 || w.Header().Get("Location") != to {
			t.Errorf("%s: got %d to %q", from, w.Code, w.Header().Get("Location"))
		}
	}
}

func TestMux_Nested(t *testing.T) {
	inner := NewMux(nil)
	inner.Handle("GET /api/users", ok)
	outer := NewMux(nil)
	outer.HandleHTTP("/api/", inner)
	if w := serve(outer, "GET", "/api/users", ""); w.Code != 200 {
		t.Errorf("got %d", w.Code)
	}
	wantError(t, serve(outer, "GET", "/api/x", ""), 404, "NOT_FOUND")
}

func TestResponseWriter_Flush(t *testing.T) {
	m := NewMux(nil)
	m.Handle("GET /", func(w http.ResponseWriter, _ *http.Request) error {
		_, _ = io.WriteString(w, "x")
		if _, ok := w.(http.Flusher); !ok {
			t.Error("w must be a Flusher")
		}
		return http.NewResponseController(w).Flush()
	})
	w := httptest.NewRecorder()
	m.ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	if w.Code != 200 || !w.Flushed {
		t.Errorf("got %d, flushed %v", w.Code, w.Flushed)
	}
}
