package producer

import (
	"strings"
	"testing"
)

func TestConfigFromEnv_MissingRequired(t *testing.T) {
	_, err := ConfigFromEnv("SQS")
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, key := range []string{"SQS_QUEUE_URL"} {
		if !strings.Contains(err.Error(), key) {
			t.Errorf("error does not mention %s: %v", key, err)
		}
	}
}

func TestConfigFromEnv_OK(t *testing.T) {
	t.Setenv("SQS_QUEUE_URL", "v")
	got, err := ConfigFromEnv("SQS")
	if err != nil {
		t.Fatal(err)
	}
	want := ProducerConfig{
		QueueURL: "v",
	}
	if got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
}
