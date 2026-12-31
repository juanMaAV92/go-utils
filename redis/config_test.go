package redis

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestConfigFromEnv(t *testing.T) {
	for k, v := range map[string]string{
		"SESSION_REDIS_HOST": "h", "SESSION_REDIS_PASSWORD": "hunter2", "SESSION_REDIS_TLS": "true",
		"SESSION_REDIS_KEY_PREFIX": "orders", "SESSION_REDIS_DB": "2",
	} {
		t.Setenv(k, v)
	}
	got, err := ConfigFromEnv("SESSION_REDIS")
	want := Config{
		Host: "h", Port: 6379, Password: "hunter2", DB: 2, TLS: true, KeyPrefix: "orders",
		ReadTimeout: 3 * time.Second, WriteTimeout: 3 * time.Second, ConnectTimeout: 5 * time.Second,
	}
	if err != nil || got != want {
		t.Errorf("got %+v, %v", got, err)
	}
}

func TestConfigFromEnv_ReportsEverything(t *testing.T) {
	t.Setenv("REDIS_PORT", "hunter2")
	t.Setenv("REDIS_TLS", "hunter2")
	_, err := ConfigFromEnv("REDIS")
	if err == nil {
		t.Fatal("want an error")
	}
	for _, name := range []string{"REDIS_HOST", "REDIS_PORT", "REDIS_TLS"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("%s is missing in %q", name, err)
		}
	}
	if strings.Contains(err.Error(), "hunter2") {
		t.Errorf("the value is in %q", err)
	}
}

func TestConfig_HidesThePassword(t *testing.T) {
	cfg := Config{Host: "h", Username: "u", Password: "hunter2"}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{fmt.Sprintf("%v %+v %#v %s", cfg, cfg, cfg, &cfg), string(raw)} {
		if strings.Contains(text, "hunter2") || !strings.Contains(text, "h") {
			t.Errorf("got %s", text)
		}
	}
}

func TestConfig_Validate(t *testing.T) {
	for name, change := range map[string]func(*Config){
		"host":     func(c *Config) { c.Host = "" },
		"port":     func(c *Config) { c.Port = 70000 },
		"db":       func(c *Config) { c.DB = -1 },
		"pool":     func(c *Config) { c.PoolSize = -1 },
		"duration": func(c *Config) { c.ReadTimeout = -1 },
	} {
		cfg := Config{Host: "h"}.withDefaults()
		if err := cfg.validate(); err != nil {
			t.Fatal(err)
		}
		change(&cfg)
		if cfg.validate() == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestConfig_TLS(t *testing.T) {
	if o := (Config{Host: "h", Port: 1}).options(); o.TLSConfig != nil || o.Addr != "h:1" {
		t.Errorf("got %+v", o)
	}
	if o := (Config{Host: "h", TLS: true}).options(); o.TLSConfig.ServerName != "h" {
		t.Errorf("got %q", o.TLSConfig.ServerName)
	}
	if o := (Config{Host: "h", TLS: true, TLSServerName: "s"}).options(); o.TLSConfig.ServerName != "s" {
		t.Errorf("got %q", o.TLSConfig.ServerName)
	}
	if o := (Config{Host: "::1", Port: 1}).options(); o.Addr != "[::1]:1" {
		t.Errorf("got %q", o.Addr)
	}
}
