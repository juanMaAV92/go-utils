package sessions_test

import (
	"errors"
	"net/http"

	apierrors "github.com/juanMaAV92/go-utils/errors"
	"github.com/juanMaAV92/go-utils/redis"
	"github.com/juanMaAV92/go-utils/sessions"
	"github.com/juanMaAV92/go-utils/web"
)

type Data struct {
	Role string `json:"role"`
}

func Example() {
	var cache *redis.Cache // from redis.New
	store, err := sessions.New(cache, sessions.WithMaxPerUser(5))
	if err != nil {
		return
	}
	mux := web.NewMux(nil)
	mux.Handle("POST /login", func(w http.ResponseWriter, r *http.Request) error {
		// Check the credentials first.
		id, err := store.Create(r.Context(), "user-1", Data{Role: "admin"})
		if err != nil {
			return err
		}
		http.SetCookie(w, &http.Cookie{
			Name: "session", Value: id, Path: "/", HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode,
		})
		return web.JSON(w, http.StatusOK, nil)
	})
	mux.Handle("GET /me", func(w http.ResponseWriter, r *http.Request) error {
		cookie, err := r.Cookie("session")
		if err != nil {
			return apierrors.ErrUnauthorized()
		}
		session, err := sessions.Get[Data](r.Context(), store, cookie.Value)
		if errors.Is(err, sessions.ErrNotFound) {
			return apierrors.ErrUnauthorized()
		}
		if err != nil {
			return err
		}
		if err := store.Touch(r.Context(), cookie.Value); err != nil && !errors.Is(err, sessions.ErrNotFound) {
			return err
		}
		return web.JSON(w, http.StatusOK, session.Data)
	})
}
