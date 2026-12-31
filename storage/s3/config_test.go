package s3

import (
	"strings"
	"testing"
)

func TestConfigFromEnv_MissingRequired(t *testing.T) {
	_, err := ConfigFromEnv("S3")
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, key := range []string{"S3_REGION"} {
		if !strings.Contains(err.Error(), key) {
			t.Errorf("error does not mention %s: %v", key, err)
		}
	}
}

func TestConfigFromEnv_OK(t *testing.T) {
	t.Setenv("S3_REGION", "v")
	got, err := ConfigFromEnv("S3")
	if err != nil {
		t.Fatal(err)
	}
	want := Config{
		Region: "v",
	}
	if got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}
