package scheduler

import (
	"strings"
	"testing"
)

func TestConfigFromEnv_MissingRequired(t *testing.T) {
	_, err := ConfigFromEnv("SCH")
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, key := range []string{"SCH_REGION", "SCH_ROLE_ARN"} {
		if !strings.Contains(err.Error(), key) {
			t.Errorf("error does not mention %s: %v", key, err)
		}
	}
}

func TestConfigFromEnv_OK(t *testing.T) {
	t.Setenv("SCH_REGION", "v")
	t.Setenv("SCH_ROLE_ARN", "v")
	got, err := ConfigFromEnv("SCH")
	if err != nil {
		t.Fatal(err)
	}
	want := Config{
		Region:  "v",
		RoleArn: "v",
	}
	if got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}
