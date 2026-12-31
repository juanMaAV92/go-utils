package sqs

import (
	"context"
	"fmt"
	"math/rand/v2"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	awssqs "github.com/aws/aws-sdk-go-v2/service/sqs"
)

// chaos is a queue that fails, takes long, does not answer or answers in part, until
// it is calm.
type chaos struct {
	*fakeQueue
	mu    sync.Mutex
	r     *rand.Rand
	calm  atomic.Bool
	calls atomic.Int64
}

func (c *chaos) roll(n int) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.r.IntN(n)
}

func (c *chaos) trouble(ctx context.Context) error {
	c.calls.Add(1)
	if c.calm.Load() {
		return nil
	}
	switch c.roll(10) {
	case 0:
		return errBoom
	case 1, 2: // slow
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(c.roll(40000)) * time.Millisecond):
		}
	case 3: // silent
		<-ctx.Done()
		return ctx.Err()
	}
	return nil
}

func (c *chaos) ReceiveMessage(ctx context.Context, in *awssqs.ReceiveMessageInput, o ...func(*awssqs.Options)) (*awssqs.ReceiveMessageOutput, error) {
	if !c.calm.Load() && c.roll(10) == 0 {
		return nil, errBoom
	}
	return c.fakeQueue.ReceiveMessage(ctx, in, o...)
}

func (c *chaos) ChangeMessageVisibilityBatch(ctx context.Context, in *awssqs.ChangeMessageVisibilityBatchInput, o ...func(*awssqs.Options)) (*awssqs.ChangeMessageVisibilityBatchOutput, error) {
	if err := c.trouble(ctx); err != nil {
		return nil, err
	}
	out, err := c.fakeQueue.ChangeMessageVisibilityBatch(ctx, in, o...)
	if err == nil && !c.calm.Load() && len(out.Successful) > 0 && c.roll(5) == 0 {
		out.Successful = out.Successful[1:] // partial answer
	}
	return out, err
}

func (c *chaos) DeleteMessageBatch(ctx context.Context, in *awssqs.DeleteMessageBatchInput, o ...func(*awssqs.Options)) (*awssqs.DeleteMessageBatchOutput, error) {
	if err := c.trouble(ctx); err != nil {
		return nil, err
	}
	out, err := c.fakeQueue.DeleteMessageBatch(ctx, in, o...)
	if err == nil && !c.calm.Load() && len(out.Successful) > 0 && c.roll(5) == 0 {
		out.Successful = out.Successful[1:]
	}
	return out, err
}

func runChaos(t *testing.T, seed uint64, fifo, calmBeforeStop bool) {
	synctest.Test(t, func(t *testing.T) {
		r := rand.New(rand.NewPCG(seed, 7))
		var bodies []string
		for i := range 300 {
			bodies = append(bodies, fmt.Sprint(i))
		}
		f := &chaos{fakeQueue: newFake(bodies...), r: r}
		for i := 0; i < 300; i += 13 {
			f.reject[fmt.Sprint(i)] = true
		}
		for i := 0; i < 300; i += 7 {
			f.failOnce[fmt.Sprint(i)] = true
		}
		wps := 1 + int(seed%7)
		cfg := ConsumerConfig{WorkerPoolSize: wps, VisibilityTimeout: 30 * time.Second, MaxProcessingTime: 2 * time.Minute, QueueURL: "q"}
		if fifo {
			cfg.QueueURL = "q.fifo"
		}
		var running, peak atomic.Int32
		c, err := newConsumer(f, HandlerFunc(func(ctx context.Context, _ []byte) error {
			n := running.Add(1)
			defer running.Add(-1)
			for {
				p := peak.Load()
				if n <= p || peak.CompareAndSwap(p, n) {
					break
				}
			}
			if f.calm.Load() {
				return nil
			}
			switch f.roll(8) {
			case 0:
				return errBoom
			case 1:
				panic("oops")
			case 2:
				time.Sleep(time.Duration(f.roll(200)) * time.Second) // deaf
			case 3:
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(time.Duration(f.roll(200)) * time.Second):
				}
			case 4:
				runtime.Goexit()
			case 5:
				<-ctx.Done()
				return nil
			}
			return nil
		}), nil, cfg, "n")
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- c.Start(ctx) }()
		pause(time.Duration(60+f.roll(600)) * time.Second)
		if calmBeforeStop {
			f.calm.Store(true)
			pause(30 * time.Minute)
			c.mu.Lock()
			held, dn := len(c.held), len(c.done)
			c.mu.Unlock()
			if held != 0 || dn != 0 || len(c.hand) != len(c.slots) || len(c.slots) > c.cfg.MaxMessages || len(f.left()) != 0 {
				t.Errorf("seed %d idle: held %d done %d hand %d slots %d left %d", seed, held, dn, len(c.hand), len(c.slots), len(f.left()))
			}
		}
		begin := time.Now()
		cancel()
		err = <-done
		took := time.Since(begin)
		if took > 35*time.Second {
			t.Errorf("seed %d: Start took %s", seed, took)
		}
		if calmBeforeStop && (err != nil || took != 0) {
			t.Errorf("seed %d: calm stop gave %v after %s", seed, err, took)
		}
		calls := f.calls.Load()
		pause(time.Hour)
		c.mu.Lock()
		held := len(c.held)
		c.mu.Unlock()
		if n := f.calls.Load(); n != calls {
			t.Errorf("seed %d: %d calls after Start returned", seed, n-calls)
		}
		if len(c.slots) != 0 || held != 0 || running.Load() != 0 {
			t.Errorf("seed %d after: slots %d held %d running %d hand %d/%d err %v", seed, len(c.slots), held, running.Load(), len(c.hand), cap(c.hand), err)
		}
		if err == nil && len(c.hand) != cap(c.hand) {
			t.Errorf("seed %d: nil but hand %d/%d", seed, len(c.hand), cap(c.hand))
		}
		if int(peak.Load()) > wps {
			t.Errorf("seed %d: %d handlers at once with %d slots", seed, peak.Load(), wps)
		}
	})
}

// Whatever AWS and the handlers do, no slot is lost, Start returns in time and nothing
// goes on afterwards. A failure says its seed, which repeats it.
func TestConsumer_Chaos(t *testing.T) {
	for seed := range uint64(150) {
		t.Run(strconv.FormatUint(seed, 10), func(t *testing.T) {
			t.Parallel()
			runChaos(t, seed, seed%2 == 0, seed%3 != 0)
		})
	}
}
