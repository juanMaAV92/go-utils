package redis

import (
	"strings"
	"testing"
	"time"
)

func TestConfigFromEnv_MissingRequired(t *testing.T) {
	_, err := ConfigFromEnv("REDIS")
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, key := range []string{"REDIS_HOST"} {
		if !strings.Contains(err.Error(), key) {
			t.Errorf("error does not mention %s: %v", key, err)
		}
	}
}

func TestConfigFromEnv_OK(t *testing.T) {
	t.Setenv("REDIS_HOST", "v")
	got, err := ConfigFromEnv("REDIS")
	if err != nil {
		t.Fatal(err)
	}
	want := Config{
		Host:         "v",
		Port:         "6379",
		DB:           0,
		TLS:          false,
		ReadTimeout:  3 * time.Second,
		WriteTimeout: 3 * time.Second,
	}
	if got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}
