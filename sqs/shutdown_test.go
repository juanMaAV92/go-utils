package sqs

import (
	"context"
	"errors"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/juanMaAV92/go-utils/internal/awstest"
	"github.com/juanMaAV92/go-utils/internal/logtest"
	"github.com/juanMaAV92/go-utils/logger"
)

func TestShutdown_Finishes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake("a", "b")
		f.failOnce["b"] = true
		var cancelled atomic.Bool
		stop := start(t, f, "q", ConsumerConfig{}, nil, func(ctx context.Context, _ []byte) error {
			time.Sleep(20 * time.Second)
			cancelled.Store(ctx.Err() != nil)
			return nil
		})
		pause(time.Second)
		begin := time.Now()
		mustStop(t, stop)
		if took := time.Since(begin); cancelled.Load() || len(f.left()) != 0 || took != 20*time.Second {
			t.Errorf("cancelled %v, left %v, it took %s", cancelled.Load(), f.left(), took)
		}
	})
}

func TestShutdown_Slow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, log := newFake("obeys", "fails", "ends", "deaf"), &logtest.Recorder{}
		var cause atomic.Value
		deaf := make(chan struct{})
		stop := start(t, f, "q", ConsumerConfig{}, log, func(ctx context.Context, body []byte) error {
			switch string(body) {
			case "deaf":
				<-deaf
				return nil
			case "fails": // by itself, before it is cancelled
				time.Sleep(10 * time.Second)
				return errBoom
			}
			<-ctx.Done()
			cause.Store(context.Cause(ctx))
			if string(body) == "ends" {
				return nil
			}
			return ctx.Err()
		})
		pause(time.Second)
		begin := time.Now()
		err := stop()
		if took := time.Since(begin); !errors.Is(err, ErrShutdown) || took != 35*time.Second {
			t.Errorf("got %v after %s", err, took)
		}
		if got, _ := cause.Load().(error); !errors.Is(got, ErrShutdown) {
			t.Errorf("the cause is %v", got)
		}
		if !slices.Equal(f.returned, []string{"obeys"}) || !slices.Equal(f.left(), []string{"obeys", "fails", "deaf"}) {
			t.Errorf("returned %v, left %v", f.returned, f.left())
		}
		renewals, deletions := f.renewals, len(f.batches)
		close(deaf)
		pause(5 * time.Minute)
		if f.renewals != renewals || len(f.batches) != deletions {
			t.Error("it did something after Start returned")
		}
		if n := len(log.Entries(logger.ErrorLevel)); n != 2 {
			t.Errorf("%d errors: %s", n, log.Text())
		}
	})
}

func TestShutdown_SlowButEnds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake("a")
		stop := start(t, f, "q", ConsumerConfig{ShutdownTimeout: time.Second}, nil, func(ctx context.Context, _ []byte) error {
			<-ctx.Done()
			return ctx.Err()
		})
		pause(time.Second)
		begin := time.Now()
		if err := stop(); !errors.Is(err, ErrShutdown) || time.Since(begin) != time.Second {
			t.Errorf("got %v after %s", err, time.Since(begin))
		}
	})
}

func TestShutdown_DeleteWithoutAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake("a")
		f.onDelete = func(ctx context.Context, _ []string) error { <-ctx.Done(); return ctx.Err() }
		stop := start(t, f, "q", ConsumerConfig{}, nil, func(context.Context, []byte) error { return nil })
		pause(time.Second)
		begin := time.Now()
		if err := stop(); !errors.Is(err, ErrShutdown) || time.Since(begin) != 35*time.Second {
			t.Errorf("got %v after %s", err, time.Since(begin))
		}
	})
}

func TestShutdown_ReturnsNotStarted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := &receiver{newFake("a", "b"), make(chan struct{})}
		var calls atomic.Int32
		c, err := newConsumer(f, HandlerFunc(func(context.Context, []byte) error { calls.Add(1); return nil }), nil, ConsumerConfig{QueueURL: "q"}, "n")
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- c.Start(ctx) }()
		pause(time.Second)
		cancel()
		close(f.answer)
		if err := <-done; err != nil || calls.Load() != 0 || !slices.Equal(f.returned, []string{"a", "b"}) {
			t.Errorf("got %v, %d calls, returned %v", err, calls.Load(), f.returned)
		}
		if err := c.Start(t.Context()); err == nil {
			t.Error("it started twice")
		}
	})
}

func TestShutdown_SilentAWS(t *testing.T) {
	c, err := NewClient(t.Context(), Config{Region: "us-east-1", Endpoint: awstest.Silent(t)})
	if err != nil {
		t.Fatal(err)
	}
	log := &logtest.Recorder{}
	stop := start(t, c, "http://localhost/q", ConsumerConfig{}, log, func(context.Context, []byte) error { return nil })
	time.Sleep(200 * time.Millisecond)
	begin := time.Now()
	mustStop(t, stop)
	if took := time.Since(begin); took > 2*time.Second || len(log.Entries(logger.ErrorLevel)) != 0 {
		t.Errorf("it took %s: %s", took, log.Text())
	}
}

func TestPollError_Backoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, log := newFake("a"), &logtest.Recorder{}
		asked := func() int { return f.count(func(f *fakeQueue) int { return len(f.asked) }) }
		f.onReceive = func(context.Context) error {
			if asked() <= 3 {
				return errBoom
			}
			return nil
		}
		stop := start(t, f, "q", ConsumerConfig{PollErrorBackoff: 10 * time.Second}, log, func(context.Context, []byte) error { return nil })
		pause(29 * time.Second)
		if n := len(log.Entries(logger.ErrorLevel)); asked() != 3 || n != 3 {
			t.Errorf("%d requests and %d errors", asked(), n)
		}
		pause(2 * time.Second)
		if len(f.left()) != 0 {
			t.Error("it did not recover")
		}
		mustStop(t, stop)
	})
	synctest.Test(t, func(t *testing.T) {
		f := newFake()
		f.onReceive = func(context.Context) error { return errBoom }
		stop := start(t, f, "q", ConsumerConfig{PollErrorBackoff: time.Hour}, nil, func(context.Context, []byte) error { return nil })
		pause(time.Second)
		begin := time.Now()
		if mustStop(t, stop); time.Since(begin) != 0 {
			t.Errorf("it took %s", time.Since(begin))
		}
	})
}
