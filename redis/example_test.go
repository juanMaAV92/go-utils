package redis_test

import (
	"context"
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/juanMaAV92/go-utils/logger"
	"github.com/juanMaAV92/go-utils/postgres"
	"github.com/juanMaAV92/go-utils/redis"
	"github.com/juanMaAV92/go-utils/redis/ratelimit"
	"github.com/juanMaAV92/go-utils/web"
)

type Order struct {
	ID    int64  `db:"id" json:"id"`
	State string `db:"state" json:"state"`
}

// Orders reads through the cache.
type Orders struct {
	db    *postgres.DB
	cache *redis.Cache
}

func (o Orders) group(client string) *redis.Group { return o.cache.Group("client:" + client) }

func (o Orders) List(ctx context.Context, client string) ([]Order, error) {
	return redis.GetOrSet(ctx, o.group(client), "orders", func(ctx context.Context) ([]Order, error) {
		return postgres.Many[Order](ctx, o.db, `SELECT id, state FROM orders WHERE client_id = $1`, client)
	}, redis.WithTTL(10*time.Minute), redis.WithJitter(0.1))
}

func (o Orders) Close(ctx context.Context, client string, id int64) error {
	return o.db.Tx(ctx, func(ctx context.Context) error {
		if _, err := postgres.Exec(ctx, o.db, `UPDATE orders SET state = 'closed' WHERE id = $1 AND client_id = $2`, id, client); err != nil {
			return err
		}
		// After the commit: before it, another request could store the old data again.
		return postgres.AfterCommit(ctx, func(ctx context.Context) { _ = o.group(client).Invalidate(ctx) })
	})
}

func Example() {
	ctx := context.Background()
	logs := logger.New("orders", "production")
	cfg, err := redis.ConfigFromEnv("REDIS")
	if err != nil {
		log.Fatal(err)
	}
	cache, err := redis.New(ctx, cfg, logs)
	if err != nil {
		log.Fatal(err)
	}
	limiter, err := ratelimit.New(cache, "api", 100, time.Minute)
	if err != nil {
		log.Fatal(err)
	}

	mux := web.NewMux(logs)
	mux.Use(web.RateLimit(limiter, web.ByIP, logs))
	mux.Handle("POST /codes/{code}", func(w http.ResponseWriter, r *http.Request) error {
		user, err := redis.Get[string](r.Context(), cache, "code:"+r.PathValue("code"), redis.WithDeleteAfterGet())
		if errors.Is(err, redis.ErrKeyNotFound) {
			return web.JSON(w, http.StatusNotFound, nil)
		}
		if err != nil {
			return err
		}
		return web.JSON(w, http.StatusOK, map[string]string{"user": user})
	})

	srv := web.NewServer(":8080", mux, logs)
	mux.HandleHTTP("GET /ready", srv.Ready(web.Check{Name: "redis", Fn: cache.Ping}))
	srv.OnClose("redis", cache.Close)
	if err := srv.Run(ctx); err != nil {
		log.Fatal(err)
	}
}
