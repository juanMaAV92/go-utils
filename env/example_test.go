package env_test

import (
	"fmt"
	"os"
	"time"

	"github.com/juanMaAV92/go-utils/env"
)

type DBConfig struct {
	Host string `env:"HOST,required"`
}

type Config struct {
	Port    int           `env:"PORT" default:"8080"`
	Timeout time.Duration `env:"TIMEOUT" default:"30s"`
	Origins []string      `env:"ORIGINS"`
	DB      DBConfig      `envPrefix:"DB"`
}

func ExampleLoad() {
	_ = os.Setenv("SHOP_DB_HOST", "localhost")
	_ = os.Setenv("SHOP_ORIGINS", "a.com, b.com")
	cfg, err := env.Load[Config](env.WithPrefix("SHOP"))
	fmt.Println(cfg.Port, cfg.Timeout, cfg.Origins, cfg.DB.Host, err)
	// Output: 8080 30s [a.com b.com] localhost <nil>
}
