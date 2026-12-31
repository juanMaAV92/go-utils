package postgres

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestConfigFromEnv(t *testing.T) {
	for k, v := range map[string]string{
		"ORDERS_HOST": "h", "ORDERS_USER": "u", "ORDERS_PASSWORD": "hunter2", "ORDERS_NAME": "n",
		"ORDERS_MAX_POOL_SIZE": "7", "ORDERS_SLOW_QUERY": "0s",
	} {
		t.Setenv(k, v)
	}
	got, err := ConfigFromEnv("ORDERS")
	want := Config{
		Host: "h", Port: 5432, User: "u", Password: "hunter2", Name: "n", SSLMode: "require",
		MaxPoolSize: 7, MaxLifeTime: 5 * time.Minute, MaxIdleTime: 5 * time.Minute,
		ConnectTimeout: 5 * time.Second, AcquireTimeout: 5 * time.Second,
	}
	if err != nil || got != want {
		t.Errorf("got %+v, %v", got, err)
	}
}

func TestConfigFromEnv_ReportsEverything(t *testing.T) {
	t.Setenv("DB_PORT", "hunter2")
	_, err := ConfigFromEnv("DB")
	if err == nil {
		t.Fatal("want an error")
	}
	for _, name := range []string{"DB_HOST", "DB_PORT", "DB_USER", "DB_PASSWORD", "DB_NAME"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("%s is missing in %q", name, err)
		}
	}
	if strings.Contains(err.Error(), "hunter2") {
		t.Errorf("the value is in %q", err)
	}
}

func TestConfig_HidesPassword(t *testing.T) {
	cfg := Config{Host: "h", User: "u", Password: "hunter2", Name: "n"}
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

func TestConfig_Defaults(t *testing.T) {
	got := Config{Host: "h"}.withDefaults()
	want := Config{
		Host: "h", Port: 5432, SSLMode: "require", MaxPoolSize: 10, MaxLifeTime: 5 * time.Minute,
		MaxIdleTime: 5 * time.Minute, ConnectTimeout: 5 * time.Second, AcquireTimeout: 5 * time.Second,
	}
	if got != want {
		t.Errorf("got %+v", got)
	}
}
