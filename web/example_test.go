package web_test

import (
	"context"
	"log"
	"net/http"
	"time"

	"github.com/juanMaAV92/go-utils/errors"
	"github.com/juanMaAV92/go-utils/logger"
	"github.com/juanMaAV92/go-utils/web"
)

type User struct {
	ID   string `json:"id"`
	Name string `json:"name" validate:"required"`
}

type Users interface {
	Find(ctx context.Context, id string) (User, error)
	Create(ctx context.Context, u User) (User, error)
	Ping(ctx context.Context) error
	Close(ctx context.Context) error
}

func Example() {
	var users Users // your repository
	logs := logger.New("users", "production")

	proxies, err := web.ParsePrefixes([]string{"10.0.0.0/8"})
	if err != nil {
		log.Fatal(err)
	}
	cors, err := web.CORS(web.CORSConfig{AllowedOrigins: []string{"https://app.example.com"}})
	if err != nil {
		log.Fatal(err)
	}
	limiter, err := web.NewMemoryLimiter(100, time.Minute)
	if err != nil {
		log.Fatal(err)
	}

	mux := web.NewMux(logs)
	mux.Use(
		web.Trace(), web.RequestID(), web.RealIP(proxies),
		web.AccessLog(logs, web.SkipPaths("/health/live", "/health/ready")),
		web.Recover(logs), web.SecurityHeaders(web.SecurityConfig{}), cors,
	)
	mux.Handle("GET /users/{id}", func(w http.ResponseWriter, r *http.Request) error {
		id, err := web.PathUUID(r, "id")
		if err != nil {
			return err
		}
		user, err := users.Find(r.Context(), id.String())
		if err != nil {
			return err // an *errors.ErrorResponse keeps its status; anything else is a logged 500
		}
		return web.JSON(w, http.StatusOK, user)
	})
	mux.Handle("POST /users", func(w http.ResponseWriter, r *http.Request) error {
		in, err := web.Bind[User](r)
		if err != nil {
			return err
		}
		if in.Name == "admin" {
			return errors.ErrConflict("that name is taken")
		}
		user, err := users.Create(r.Context(), in)
		if err != nil {
			return err
		}
		return web.JSON(w, http.StatusCreated, user)
	}, web.RateLimit(limiter, web.ByIP, logs))

	srv := web.NewServer(":8080", mux, logs, web.WithDrainDelay(5*time.Second))
	mux.HandleHTTP("GET /health/live", srv.Live())
	mux.HandleHTTP("GET /health/ready", srv.Ready(web.Check{Name: "db", Fn: users.Ping}))
	srv.OnClose("db", users.Close)
	if err := srv.Run(context.Background()); err != nil {
		log.Fatal(err)
	}
}
