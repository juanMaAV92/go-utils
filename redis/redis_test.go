package redis

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	apierrors "github.com/juanMaAV92/go-utils/errors"
	"github.com/juanMaAV92/go-utils/internal/logtest"
	"github.com/juanMaAV92/go-utils/logger"
	goredis "github.com/redis/go-redis/v9"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestNew(t *testing.T) {
	c, _ := open(t, func(cfg *Config) { cfg.KeyPrefix += ":orders" })
	if err := c.Ping(t.Context()); err != nil {
		t.Fatal(err)
	}
	if key := c.Key("a"); !strings.HasSuffix(key, ":orders:a") {
		t.Errorf("got %q", key)
	}
	if key := (&Cache{}).Key("a"); key != "a" {
		t.Errorf("got %q", key)
	}
	if err := c.Close(t.Context()); err != nil {
		t.Error(err)
	}
	if err := c.Ping(t.Context()); err == nil {
		t.Error("want an error after Close")
	}
}

func TestNew_WrongPassword(t *testing.T) {
	cfg := testConfig(t)
	cfg.Username, cfg.Password = "nobody", "hunter2"
	start := time.Now()
	_, err := New(t.Context(), cfg, nil, func(o *options) { o.retryDelay = time.Hour })
	if err == nil || !strings.Contains(err.Error(), "WRONGPASS") || strings.Contains(err.Error(), "hunter2") {
		t.Errorf("got %v", err)
	}
	if time.Since(start) > time.Minute {
		t.Error("it must not try again")
	}
}

func TestConnect(t *testing.T) {
	tries := 0
	down := func(context.Context) error { tries++; return io.EOF }
	if err := connect(t.Context(), time.Nanosecond, down); !errors.Is(err, io.EOF) || tries != 3 {
		t.Errorf("got %v after %d tries", err, tries)
	}
	ctx, cancel := context.WithCancel(t.Context())
	err := connect(ctx, time.Hour, func(context.Context) error {
		time.AfterFunc(time.Millisecond, cancel)
		return io.EOF
	})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
}

func TestNew_ClientOptions(t *testing.T) {
	var got int
	cfg := testConfig(t)
	cfg.PoolSize = 7
	c, err := New(t.Context(), cfg, nil, WithClientOptions(func(o *goredis.Options) { got = o.PoolSize; o.ClientName = "mine" }))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close(t.Context()) }()
	if name := c.Client().ClientGetName(t.Context()).Val(); got != 7 || name != "mine" {
		t.Errorf("got %d, %q", got, name)
	}
}

func TestCache_ContextDeadline(t *testing.T) {
	l := listen(t) // accepts and never answers
	host, port := split(t, l)
	log := &logtest.Recorder{}
	c, err := newCache(Config{Host: host, Port: port, ReadTimeout: time.Minute, ConnectTimeout: time.Minute}.withDefaults(), log, options{})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close(t.Context()) }()
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if err := c.Ping(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("got %v", err)
	}
	if len(log.Entries(logger.WarningLevel)) != 1 || len(log.Entries(logger.ErrorLevel)) != 0 {
		t.Errorf("the caller gave up, so it is a warning: %s", log.Text())
	}
}

// lateContext is one whose deadline has passed but whose timer has not run yet, as in a
// busy machine: the socket, which has the same deadline, may expire first.
type lateContext struct{ context.Context }

func (lateContext) Deadline() (time.Time, bool) { return time.Now().Add(-time.Millisecond), true }

func TestCache_SocketExpiresBeforeTheContext(t *testing.T) {
	timeout := &net.OpError{Op: "read", Net: "tcp", Err: os.ErrDeadlineExceeded}
	log := &logtest.Recorder{}
	c := &Cache{log: log}
	late := lateContext{t.Context()}
	if err := c.fail(late, "get", timeout); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("got %v", err)
	}
	err := c.fail(late, "set", &unknownResult{timeout})
	if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, ErrMaybeApplied) {
		t.Errorf("a write: got %v", err)
	}
	if len(log.Entries(logger.WarningLevel)) != 2 || len(log.Entries(logger.ErrorLevel)) != 0 {
		t.Errorf("the caller gave up, so they are warnings: %s", log.Text())
	}

	// The timeout of the client is a failure of Redis, not of the caller.
	ctx, cancel := context.WithTimeout(t.Context(), time.Hour)
	defer cancel()
	if err := c.fail(ctx, "get", timeout); errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("own timeout: got %v", err)
	}
	if len(log.Entries(logger.ErrorLevel)) != 1 {
		t.Errorf("own timeout: %s", log.Text())
	}
}

func TestCache_Busy(t *testing.T) {
	cfg := testConfig(t)
	cfg.PoolSize = 1
	c, err := New(t.Context(), cfg, nil, WithClientOptions(func(o *goredis.Options) { o.PoolTimeout = 10 * time.Millisecond }))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close(t.Context()) }()
	taken := c.Client().Conn()
	defer func() { _ = taken.Close() }()
	if err := taken.Ping(t.Context()).Err(); err != nil {
		t.Fatal(err)
	}
	err = c.Ping(t.Context())
	var response *apierrors.ErrorResponse
	if !errors.Is(err, ErrBusy) || !errors.As(err, &response) || response.HttpCode != 503 {
		t.Errorf("got %v", err)
	}
}

func TestCache_ServerErrorHidesArguments(t *testing.T) {
	c, log := open(t)
	hidden := c.Client().Do(t.Context(), "nosuch", "hunter2").Err()
	cause, ok := errors.AsType[goredis.Error](hidden)
	if !ok || !strings.Contains(cause.Error(), "hunter2") || strings.Contains(hidden.Error(), "hunter2") {
		t.Fatal("this test needs an error with arguments")
	}
	err := c.fail(t.Context(), "get", hidden)
	if strings.Contains(err.Error()+log.Text(), "hunter2") || !errors.Is(err, cause) {
		t.Errorf("got %v, %s", err, log.Text())
	}
}

func record(t *testing.T) *tracetest.SpanRecorder {
	t.Helper()
	spans := tracetest.NewSpanRecorder()
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans)))
	t.Cleanup(func() { otel.SetTracerProvider(previous) })
	return spans
}

func TestTrace_NoKeysNorValues(t *testing.T) {
	spans := record(t)
	c, _ := open(t)
	before := len(spans.Ended())
	c.Client().Set(t.Context(), c.Key("otp:ana@x.com"), "hunter2", time.Minute)
	pipe := c.Client().TxPipeline()
	pipe.Set(t.Context(), c.Key("otp:ana@x.com"), "hunter2", time.Minute)
	_, _ = pipe.Exec(t.Context())
	ended := spans.Ended()[before:]
	if len(ended) < 2 {
		t.Fatalf("%d spans", len(ended))
	}
	for _, s := range ended {
		text := s.Name() + s.Status().Description
		for _, a := range s.Attributes() {
			text += " " + a.Value.String()
		}
		if strings.Contains(text, "ana@") || strings.Contains(text, "hunter2") {
			t.Errorf("got %s", text)
		}
	}
}

func TestTrace_ErrorsHideArguments(t *testing.T) {
	spans := record(t)
	c, _ := open(t)
	before := len(spans.Ended())
	fails := goredis.NewScript(`return redis.error_reply('ERR bad ' .. ARGV[1])`)
	_ = c.RunScript(t.Context(), fails, nil, "hunter2").Err()
	_ = c.Client().Do(t.Context(), "nosuch", "hunter2").Err()
	_, _ = c.Client().Pipelined(t.Context(), func(p goredis.Pipeliner) error {
		p.Do(t.Context(), "nosuch", "hunter2")
		return nil
	})
	failed := 0
	for _, s := range spans.Ended()[before:] {
		text := s.Name() + s.Status().Description
		if s.Status().Description != "" {
			failed++
		}
		for _, e := range s.Events() {
			for _, a := range e.Attributes {
				text += " " + a.Value.String()
			}
		}
		if strings.Contains(text, "hunter2") {
			t.Errorf("got %s", text)
		}
	}
	if failed < 3 {
		t.Errorf("only %d spans say that they failed", failed)
	}
}
