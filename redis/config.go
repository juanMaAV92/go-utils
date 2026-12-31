package redis

import (
	"crypto/tls"
	"fmt"
	"net"
	"strconv"
	"time"

	"github.com/juanMaAV92/go-utils/env"
	goredis "github.com/redis/go-redis/v9"
)

// Config says how to connect. In a Config written by hand a zero field takes the
// default of its tag.
type Config struct {
	Host           string        `env:"HOST,required"`
	Port           int           `env:"PORT" default:"6379"`
	Username       string        `env:"USERNAME"`
	Password       string        `env:"PASSWORD" json:"-"`
	DB             int           `env:"DB" default:"0"`
	TLS            bool          `env:"TLS" default:"false"`
	TLSServerName  string        `env:"TLS_SERVER_NAME"` // empty is Host
	ReadTimeout    time.Duration `env:"READ_TIMEOUT" default:"3s"`
	WriteTimeout   time.Duration `env:"WRITE_TIMEOUT" default:"3s"`
	ConnectTimeout time.Duration `env:"CONNECT_TIMEOUT" default:"5s"` // of each attempt
	PoolSize       int           `env:"POOL_SIZE" default:"0"`        // 0 is 10 per CPU
	KeyPrefix      string        `env:"KEY_PREFIX"`                   // of every key: "{prefix}:{key}"
}

// ConfigFromEnv reads a Config from the environment: with "REDIS", from REDIS_HOST,
// REDIS_PORT and so on. Its error lists everything that is missing or wrong, without
// values.
func ConfigFromEnv(prefix string) (Config, error) {
	return env.Load[Config](env.WithPrefix(prefix))
}

// String leaves the password out.
func (c Config) String() string {
	return fmt.Sprintf("redis.Config{%s/%d tls=%t prefix=%q}", c.addr(), c.DB, c.TLS, c.KeyPrefix)
}

// GoString leaves the password out.
func (c Config) GoString() string { return c.String() }

func (c Config) addr() string { return net.JoinHostPort(c.Host, strconv.Itoa(c.Port)) }

func (c Config) withDefaults() Config {
	setDefault(&c.Port, 6379)
	setDefault(&c.ReadTimeout, 3*time.Second)
	setDefault(&c.WriteTimeout, 3*time.Second)
	setDefault(&c.ConnectTimeout, 5*time.Second)
	return c
}

func setDefault[T comparable](field *T, value T) {
	var zero T
	if *field == zero {
		*field = value
	}
}

func (c Config) validate() error {
	switch {
	case c.Host == "":
		return fmt.Errorf("redis: Host is required")
	case c.Port < 1 || c.Port > 65535:
		return fmt.Errorf("redis: Port %d is not valid", c.Port)
	case c.DB < 0:
		return fmt.Errorf("redis: DB %d is not valid", c.DB)
	case c.PoolSize < 0:
		return fmt.Errorf("redis: PoolSize %d is not valid", c.PoolSize)
	case c.ReadTimeout < 0 || c.WriteTimeout < 0 || c.ConnectTimeout < 0:
		return fmt.Errorf("redis: a duration cannot be negative")
	}
	return nil
}

func (c Config) options() *goredis.Options {
	o := &goredis.Options{
		Addr: c.addr(), Username: c.Username, Password: c.Password, DB: c.DB, PoolSize: c.PoolSize,
		ReadTimeout: c.ReadTimeout, WriteTimeout: c.WriteTimeout, DialTimeout: c.ConnectTimeout,
		ContextTimeoutEnabled: true, // without it the deadline of a context is ignored
	}
	if c.TLS {
		o.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12, ServerName: c.TLSServerName}
		if c.TLSServerName == "" {
			o.TLSConfig.ServerName = c.Host
		}
	}
	return o
}
