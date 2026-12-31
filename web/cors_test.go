package web

import (
	"net/http"
	"testing"
	"time"
)

func corsMux(t *testing.T, cfg CORSConfig) *Mux {
	t.Helper()
	mw, err := CORS(cfg)
	if err != nil {
		t.Fatal(err)
	}
	m := NewMux(nil)
	m.Use(mw)
	m.Handle("GET /x", ok)
	return m
}

const allowOrigin = "Access-Control-Allow-Origin"

func TestCORS_Origins(t *testing.T) {
	m := corsMux(t, CORSConfig{AllowedOrigins: []string{"https://app.io", "https://*.example.com", "http://localhost:3000"}})
	for origin, allowed := range map[string]bool{
		"https://app.io":               true,
		"https://a.example.com":        true,
		"https://a.b.example.com":      true,
		"http://localhost:3000":        true,
		"http://app.io":                false,
		"https://app.io:8443":          false,
		"https://example.com":          false,
		"https://evilexample.com":      false,
		"https://example.com.evil.io":  false,
		"https://evil.io/.example.com": false,
		"https://evil.io?.example.com": false,
		"https://.example.com":         false,
		"null":                         false,
	} {
		h := serve(m, "GET", "/x", "", "Origin", origin).Header()
		if got := h.Get(allowOrigin); (got == origin) != allowed || !allowed && got != "" {
			t.Errorf("%s: got %q", origin, got)
		}
		if h.Get("Vary") != "Origin" {
			t.Errorf("%s: Vary %q", origin, h.Get("Vary"))
		}
	}
	if h := serve(m, "GET", "/x", "").Header(); h.Get(allowOrigin) != "" || h.Get("Vary") != "Origin" {
		t.Errorf("without Origin: %v", h)
	}
	w := serve(m, "GET", "/nothing", "", "Origin", "https://app.io")
	if w.Code != 404 || w.Header().Get(allowOrigin) == "" {
		t.Error("the browser must be able to read an error")
	}
}

func TestCORS_Preflight(t *testing.T) {
	m := corsMux(t, CORSConfig{AllowedOrigins: []string{"https://app.io"}, AllowCredentials: true, ExposedHeaders: []string{"X-Total"}, MaxAge: time.Minute})
	preflight := func(origin string) (int, http.Header) {
		w := serve(m, "OPTIONS", "/x", "", "Origin", origin, "Access-Control-Request-Method", "PUT")
		return w.Code, w.Header()
	}
	code, h := preflight("https://app.io")
	for name, want := range map[string]string{
		allowOrigin:                        "https://app.io",
		"Access-Control-Allow-Methods":     "GET, HEAD, POST, PUT, PATCH, DELETE",
		"Access-Control-Allow-Headers":     "Authorization, Content-Type",
		"Access-Control-Allow-Credentials": "true",
		"Access-Control-Max-Age":           "60",
	} {
		if h.Get(name) != want {
			t.Errorf("%s: got %q, want %q", name, h.Get(name), want)
		}
	}
	if code != 204 {
		t.Errorf("got %d", code)
	}
	if code, h := preflight("https://evil.io"); code != 204 || h.Get(allowOrigin) != "" || h.Get("Access-Control-Allow-Methods") != "" {
		t.Errorf("got %d %v", code, h)
	}
	if got := serve(m, "GET", "/x", "", "Origin", "https://app.io").Header().Get("Access-Control-Expose-Headers"); got != "X-Total" {
		t.Errorf("got %q", got)
	}
	if w := serve(m, "OPTIONS", "/x", ""); w.Code != 405 {
		t.Errorf("an OPTIONS that is not a preflight follows its way, got %d", w.Code)
	}
}

func TestCORS_Any(t *testing.T) {
	m := corsMux(t, CORSConfig{AllowedOrigins: []string{"*"}})
	if got := serve(m, "GET", "/x", "", "Origin", "https://a.io").Header().Get(allowOrigin); got != "*" {
		t.Errorf("got %q", got)
	}
}

func TestCORS_InvalidConfig(t *testing.T) {
	for name, cfg := range map[string]CORSConfig{
		"empty":                  {},
		"any with credentials":   {AllowedOrigins: []string{"*"}, AllowCredentials: true},
		"path":                   {AllowedOrigins: []string{"https://a.io/x"}},
		"trailing slash":         {AllowedOrigins: []string{"https://a.io/"}},
		"no scheme":              {AllowedOrigins: []string{"a.io"}},
		"wildcard in the middle": {AllowedOrigins: []string{"https://a.*.io"}},
	} {
		if _, err := CORS(cfg); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}
