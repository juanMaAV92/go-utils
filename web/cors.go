package web

import (
	stderrors "errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// CORSConfig says which web pages may call the API from a browser.
type CORSConfig struct {
	AllowedOrigins   []string      // exact, "https://*.example.com", or "*" for any
	AllowedMethods   []string      // default GET, HEAD, POST, PUT, PATCH, DELETE
	AllowedHeaders   []string      // default Authorization, Content-Type
	ExposedHeaders   []string      // response headers that the page can read
	AllowCredentials bool          // cookies; not valid with "*"
	MaxAge           time.Duration // of a preflight; default 10 minutes
}

// CORS answers preflight requests and adds the CORS headers. Use it with Mux.Use,
// so it also covers errors and routes without OPTIONS.
func CORS(cfg CORSConfig) (Middleware, error) {
	anyOrigin := slices.Contains(cfg.AllowedOrigins, "*")
	if len(cfg.AllowedOrigins) == 0 {
		return nil, stderrors.New("web: CORS needs at least one origin")
	}
	if anyOrigin && cfg.AllowCredentials {
		return nil, stderrors.New(`web: CORS cannot allow credentials for the origin "*"`)
	}
	for _, origin := range cfg.AllowedOrigins {
		if origin != "*" && !validOrigin(strings.Replace(origin, "://*.", "://", 1)) {
			return nil, fmt.Errorf("web: CORS origin %q must look like https://example.com", origin)
		}
	}
	if len(cfg.AllowedMethods) == 0 {
		cfg.AllowedMethods = []string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE"}
	}
	if len(cfg.AllowedHeaders) == 0 {
		cfg.AllowedHeaders = []string{"Authorization", "Content-Type"}
	}
	if cfg.MaxAge <= 0 {
		cfg.MaxAge = 10 * time.Minute
	}
	methods, headers := strings.Join(cfg.AllowedMethods, ", "), strings.Join(cfg.AllowedHeaders, ", ")
	exposed, maxAge := strings.Join(cfg.ExposedHeaders, ", "), strconv.Itoa(int(cfg.MaxAge.Seconds()))

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			h := w.Header()
			h.Add("Vary", "Origin")
			origin := r.Header.Get("Origin")
			preflight := r.Method == http.MethodOptions && origin != "" && r.Header.Get("Access-Control-Request-Method") != ""
			if origin != "" && (anyOrigin || allowedOrigin(cfg.AllowedOrigins, origin)) {
				if anyOrigin {
					origin = "*"
				}
				h.Set("Access-Control-Allow-Origin", origin)
				if cfg.AllowCredentials {
					h.Set("Access-Control-Allow-Credentials", "true")
				}
				switch {
				case preflight:
					h.Set("Access-Control-Allow-Methods", methods)
					h.Set("Access-Control-Allow-Headers", headers)
					h.Set("Access-Control-Max-Age", maxAge)
				case exposed != "":
					h.Set("Access-Control-Expose-Headers", exposed)
				}
			}
			if preflight {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			next.ServeHTTP(w, r)
		})
	}, nil
}

func allowedOrigin(allowed []string, origin string) bool {
	if !validOrigin(origin) {
		return false
	}
	return slices.ContainsFunc(allowed, func(pattern string) bool {
		scheme, domain, wildcard := strings.Cut(pattern, "*")
		if !wildcard {
			return origin == pattern
		}
		return strings.HasPrefix(origin, scheme) && strings.HasSuffix(origin, domain) && len(origin) > len(scheme)+len(domain)
	})
}

// validOrigin accepts only scheme://host[:port].
func validOrigin(origin string) bool {
	u, err := url.Parse(origin)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" &&
		!strings.Contains(u.Host, "*") && origin == u.Scheme+"://"+u.Host
}
