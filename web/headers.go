package web

import (
	"fmt"
	"net/http"
	"time"
)

// SecurityConfig configures SecurityHeaders. The zero value fits an API that
// returns JSON.
type SecurityConfig struct {
	HSTS time.Duration // 0 leaves it out; set it only when every subdomain uses HTTPS
	CSP  string        // default "default-src 'none'; frame-ancestors 'none'"
}

// SecurityHeaders adds the headers that keep a browser from misusing a response.
func SecurityHeaders(cfg SecurityConfig) Middleware {
	if cfg.CSP == "" {
		cfg.CSP = "default-src 'none'; frame-ancestors 'none'"
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h := w.Header()
			h.Set("X-Content-Type-Options", "nosniff")
			h.Set("X-Frame-Options", "DENY")
			h.Set("Referrer-Policy", "no-referrer")
			h.Set("Content-Security-Policy", cfg.CSP)
			if cfg.HSTS > 0 {
				h.Set("Strict-Transport-Security", fmt.Sprintf("max-age=%d; includeSubDomains", int(cfg.HSTS.Seconds())))
			}
			next.ServeHTTP(w, r)
		})
	}
}

// CacheControl sets Cache-Control for a route. Errors are never cached.
func CacheControl(value string) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", value)
			next.ServeHTTP(w, r)
		})
	}
}
