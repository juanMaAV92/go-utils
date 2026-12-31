package sns

import (
	"strings"
	"testing"
)

func TestConfigFromEnv_MissingRequired(t *testing.T) {
	_, err := ConfigFromEnv("SNS")
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, key := range []string{"SNS_REGION"} {
		if !strings.Contains(err.Error(), key) {
			t.Errorf("error does not mention %s: %v", key, err)
		}
	}
}

func TestConfigFromEnv_OK(t *testing.T) {
	t.Setenv("SNS_REGION", "v")
	got, err := ConfigFromEnv("SNS")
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
