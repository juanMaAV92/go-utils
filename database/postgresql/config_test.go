package postgresql

import (
	"strings"
	"testing"
	"time"
)

func TestConfigFromEnv_MissingRequired(t *testing.T) {
	_, err := ConfigFromEnv("DB")
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, key := range []string{"DB_HOST", "DB_USER", "DB_PASSWORD", "DB_NAME"} {
		if !strings.Contains(err.Error(), key) {
			t.Errorf("error does not mention %s: %v", key, err)
		}
	}
}

func TestConfigFromEnv_OK(t *testing.T) {
	t.Setenv("DB_HOST", "v")
	t.Setenv("DB_USER", "v")
	t.Setenv("DB_PASSWORD", "v")
	t.Setenv("DB_NAME", "v")
	got, err := ConfigFromEnv("DB")
	if err != nil {
		t.Fatal(err)
	}
	want := Config{
		Host:         "v",
		User:         "v",
		Password:     "v",
		Name:         "v",
		Port:         "5432",
		SSLMode:      "require",
		MaxPoolSize:  10,
		MaxIdleConns: 5,
		MaxLifeTime:  5 * time.Minute,
	}
	if got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}
