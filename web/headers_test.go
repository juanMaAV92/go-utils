package web

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/juanMaAV92/go-utils/errors"
)

func TestSecurityHeaders(t *testing.T) {
	m := NewMux(nil)
	m.Use(SecurityHeaders(SecurityConfig{HSTS: 24 * time.Hour}))
	h := serve(m, "GET", "/nothing", "").Header()
	for name, want := range map[string]string{
		"X-Content-Type-Options":    "nosniff",
		"X-Frame-Options":           "DENY",
		"Referrer-Policy":           "no-referrer",
		"Content-Security-Policy":   "default-src 'none'; frame-ancestors 'none'",
		"Strict-Transport-Security": "max-age=86400; includeSubDomains",
	} {
		if h.Get(name) != want {
			t.Errorf("%s: got %q", name, h.Get(name))
		}
	}
	m = NewMux(nil)
	m.Use(SecurityHeaders(SecurityConfig{CSP: "default-src 'self'"}))
	h = serve(m, "GET", "/nothing", "").Header()
	if h.Get("Strict-Transport-Security") != "" || h.Get("Content-Security-Policy") != "default-src 'self'" {
		t.Errorf("got %v", h)
	}
}

func TestCacheControl(t *testing.T) {
	m := NewMux(nil)
	cache := CacheControl("public, max-age=60")
	m.Handle("GET /ok", ok, cache)
	m.Handle("GET /fail", func(http.ResponseWriter, *http.Request) error { return errors.ErrNotFound() }, cache)
	if got := serve(m, "GET", "/ok", "").Header().Get("Cache-Control"); got != "public, max-age=60" {
		t.Errorf("got %q", got)
	}
	if got := serve(m, "GET", "/fail", "").Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("an error must not be cached, got %q", got)
	}
}

func TestInternalKey(t *testing.T) {
	mw, err := InternalKey("X-Internal-Key", "new", "old")
	if err != nil {
		t.Fatal(err)
	}
	m := NewMux(nil)
	m.Handle("GET /", ok, mw)
	for _, key := range []string{"new", "old"} {
		if w := serve(m, "GET", "/", "", "X-Internal-Key", key); w.Code != 200 {
			t.Errorf("%s: got %d", key, w.Code)
		}
	}
	absent := wantError(t, serve(m, "GET", "/", ""), 401, "UNAUTHORIZED")
	wrong := wantError(t, serve(m, "GET", "/", "", "X-Internal-Key", "ne"), 401, "UNAUTHORIZED")
	if strings.Join(absent.Messages, "") != strings.Join(wrong.Messages, "") {
		t.Error("the answer must not tell an absent key from a wrong one")
	}
	for _, keys := range [][]string{nil, {""}, {"a", ""}} {
		if _, err := InternalKey("X-Internal-Key", keys...); err == nil {
			t.Errorf("%q: expected an error", keys)
		}
	}
	if _, err := InternalKey("", "a"); err == nil {
		t.Error("expected an error without a header")
	}
}
