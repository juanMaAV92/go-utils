package postgres

import (
	"fmt"
	"time"

	"github.com/juanMaAV92/go-utils/env"
)

// Config says how to connect. In a Config written by hand a zero field takes the
// default of its tag, except SlowQuery.
type Config struct {
	Host           string        `env:"HOST,required"`
	Port           int           `env:"PORT" default:"5432"`
	User           string        `env:"USER,required"`
	Password       string        `env:"PASSWORD,required" json:"-"`
	Name           string        `env:"NAME,required"`
	SSLMode        string        `env:"SSLMODE" default:"require"` // as in libpq
	MaxPoolSize    int           `env:"MAX_POOL_SIZE" default:"10"`
	MinConns       int           `env:"MIN_CONNS" default:"0"`        // kept open even if idle
	MaxLifeTime    time.Duration `env:"MAX_LIFE_TIME" default:"5m"`   // of a connection
	MaxIdleTime    time.Duration `env:"MAX_IDLE_TIME" default:"5m"`   // before closing it
	ConnectTimeout time.Duration `env:"CONNECT_TIMEOUT" default:"5s"` // of each attempt
	AcquireTimeout time.Duration `env:"ACQUIRE_TIMEOUT" default:"5s"` // wait for a free connection; then ErrBusy
	SlowQuery      time.Duration `env:"SLOW_QUERY" default:"200ms"`   // logs the queries that take longer; 0 is never
}

// ConfigFromEnv reads a Config from the environment: with "DB", from DB_HOST, DB_PORT
// and so on. Its error lists everything that is missing or wrong, without values.
func ConfigFromEnv(prefix string) (Config, error) {
	return env.Load[Config](env.WithPrefix(prefix))
}

// String leaves the password out.
func (c Config) String() string {
	return fmt.Sprintf("postgres.Config{%s@%s:%d/%s sslmode=%s}", c.User, c.Host, c.Port, c.Name, c.SSLMode)
}

// GoString leaves the password out.
func (c Config) GoString() string { return c.String() }

func (c Config) withDefaults() Config {
	setDefault(&c.Port, 5432)
	setDefault(&c.SSLMode, "require")
	setDefault(&c.MaxPoolSize, 10)
	setDefault(&c.MaxLifeTime, 5*time.Minute)
	setDefault(&c.MaxIdleTime, 5*time.Minute)
	setDefault(&c.ConnectTimeout, 5*time.Second)
	setDefault(&c.AcquireTimeout, 5*time.Second)
	return c
}

func setDefault[T comparable](field *T, value T) {
	var zero T
	if *field == zero {
		*field = value
	}
}

func (c Config) validate() error {
	switch c.SSLMode {
	case "disable", "allow", "prefer", "require", "verify-ca", "verify-full":
	default:
		return fmt.Errorf("postgres: SSLMode %q is not valid", c.SSLMode)
	}
	switch {
	case c.Host == "" || c.User == "" || c.Name == "":
		return fmt.Errorf("postgres: Host, User and Name are required")
	case c.Port < 1 || c.Port > 65535:
		return fmt.Errorf("postgres: Port %d is not valid", c.Port)
	case c.MaxPoolSize < 1:
		return fmt.Errorf("postgres: MaxPoolSize %d is not valid", c.MaxPoolSize)
	case c.MinConns < 0 || c.MinConns > c.MaxPoolSize:
		return fmt.Errorf("postgres: MinConns %d is not between 0 and MaxPoolSize", c.MinConns)
	case c.MaxLifeTime < 0 || c.MaxIdleTime < 0 || c.ConnectTimeout < 0 || c.AcquireTimeout < 0 || c.SlowQuery < 0:
		return fmt.Errorf("postgres: a duration cannot be negative")
	}
	return nil
}
