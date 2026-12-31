package identity

import (
	"context"
	"net/http"
	"strings"

	"github.com/juanMaAV92/go-utils/errors"
	"github.com/juanMaAV92/go-utils/web"
)

// Middleware reads the identity from the request headers and stores it in the
// context. It answers 401 if the UserCode header is missing.
//
// Anyone can write these headers: use it only behind a gateway that checks the
// user and overwrites them.
//
//	mux.Use(identity.Middleware(identity.HeaderConfig{Extra: []string{"X-Tenant-ID"}}))
func Middleware(cfg HeaderConfig) web.Middleware {
	cfg = cfg.withDefaults()
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			userCode := strings.TrimSpace(r.Header.Get(cfg.UserCode))
			if userCode == "" {
				web.WriteError(w, r, nil, errors.ErrUnauthorized("missing user identity"))
				return
			}
			id := &Identity{
				UserCode:    userCode,
				Email:       r.Header.Get(cfg.Email),
				Roles:       splitHeader(r.Header.Get(cfg.Roles)),
				Permissions: splitHeader(r.Header.Get(cfg.Permissions)),
				Attributes:  make(map[string]string, len(cfg.Extra)),
			}
			for _, header := range cfg.Extra {
				if v := r.Header.Get(header); v != "" {
					id.Attributes[header] = v
				}
			}
			ctx := context.WithValue(WithIdentity(r.Context(), id), contextConfigKey{}, cfg)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// RequireCapability answers 403 if the identity does not have the permission.
//
//	mux.Handle("DELETE /users/{id}", deleteUser, identity.RequireCapability("users:delete"))
func RequireCapability(permission string) web.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !HasPermission(r.Context(), permission) {
				web.WriteError(w, r, nil, errors.ErrForbidden("missing required capability"))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func splitHeader(v string) []string {
	if v == "" {
		return nil
	}
	parts := strings.Split(v, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if s := strings.TrimSpace(p); s != "" {
			out = append(out, s)
		}
	}
	return out
}
