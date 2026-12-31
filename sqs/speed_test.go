package sqs

import (
	"context"
	"strconv"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func numbers(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = strconv.Itoa(i)
	}
	return out
}

func TestConsumer_DeletingTakesNoSlot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(numbers(100)...)
		release := make(chan struct{})
		f.onDelete = func(context.Context, []string) error { <-release; return nil }
		var calls atomic.Int32
		stop := start(t, f, "q", ConsumerConfig{WorkerPoolSize: 1}, nil, func(context.Context, []byte) error { calls.Add(1); return nil })
		pause(time.Minute)
		// Without an answer to the deletions it stops before it does everything in vain.
		if n := calls.Load(); n != 51 {
			t.Errorf("it processed %d", n)
		}
		close(release)
		pause(time.Minute)
		mustStop(t, stop)
		if calls.Load() != 100 || len(f.left()) != 0 {
			t.Errorf("it processed %d, left %v", calls.Load(), f.left())
		}
	})
}

func TestDeleter_FullBatchDoesNotWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake(numbers(13)...)
		release := make(chan struct{})
		f.onDelete = func(_ context.Context, bodies []string) error {
			if bodies[0] == "0" {
				<-release
			}
			return nil
		}
		stop := start(t, f, "q", ConsumerConfig{WorkerPoolSize: 20}, nil, func(_ context.Context, body []byte) error {
			n, _ := strconv.Atoi(string(body))
			time.Sleep(time.Duration(n) * time.Millisecond)
			return nil
		})
		pause(time.Second)
		if n := len(f.left()); n != 3 { // the one without answer, and two that wait for it
			t.Errorf("%d are left", n)
		}
		close(release)
		mustStop(t, stop)
		if len(f.left()) != 0 {
			t.Errorf("left %v", f.left())
		}
	})
}

func TestConsumer_Backlog(t *testing.T) {
	for _, queue := range []string{"q", "q.fifo"} {
		t.Run(queue, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newFake(numbers(100)...)
				f.onReceive = func(context.Context) error { time.Sleep(100 * time.Millisecond); return nil }
				var last atomic.Int64
				begin := time.Now()
				stop := start(t, f, queue, ConsumerConfig{WorkerPoolSize: 10}, nil, func(context.Context, []byte) error {
					time.Sleep(100 * time.Millisecond)
					last.Store(int64(time.Since(begin)))
					return nil
				})
				pause(time.Minute)
				// 100 messages of 200 ms, 10 at a time, and a bit to get going.
				if took := time.Duration(last.Load()); len(f.left()) != 0 || took > 3*time.Second {
					t.Errorf("it took %s, left %d", took, len(f.left()))
				}
				// Without messages there is one request at a time.
				before := f.count(func(f *fakeQueue) int { return len(f.asked) })
				pause(10 * time.Minute)
				if n := f.count(func(f *fakeQueue) int { return len(f.asked) }) - before; n < 28 || n > 31 {
					t.Errorf("%d requests in 10 idle minutes", n)
				}
				mustStop(t, stop)
			})
		})
	}
}
