package redis

import (
	"context"
	"fmt"
	"reflect"
	"runtime/debug"
	"sync"

	"github.com/juanMaAV92/go-utils/logger"
	"github.com/juanMaAV92/go-utils/redact"
)

var redactor = redact.New()

type flightKey struct {
	name string // in Redis
	kind reflect.Type
}

// flights shares the work of those who ask for the same at the same time.
type flights struct {
	mu      sync.Mutex
	running map[flightKey]*flight
}

type flight struct {
	waiting int // guarded by flights.mu
	cancel  context.CancelFunc
	done    chan struct{} // closed after out and err are set
	out     string
	err     error
}

// do runs fn, or waits for the run in progress. The context of fn has the values of the
// first caller and ends when nobody is waiting any more.
func (s *flights) do(ctx context.Context, key flightKey, log logger.Logger, fn func(ctx context.Context) (string, error)) (string, error) {
	s.mu.Lock()
	f := s.running[key]
	if f == nil {
		work, cancel := context.WithCancel(context.WithoutCancel(ctx))
		f = &flight{cancel: cancel, done: make(chan struct{})}
		if s.running == nil {
			s.running = map[flightKey]*flight{}
		}
		s.running[key] = f
		go s.run(work, key, f, log, fn)
	}
	f.waiting++
	s.mu.Unlock()

	select {
	case <-f.done:
		return f.out, f.err
	case <-ctx.Done():
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if f.waiting--; f.waiting == 0 {
		f.cancel()
		s.forget(key, f)
	}
	return "", fmt.Errorf("redis: get or set: %w", ctx.Err())
}

func (s *flights) run(ctx context.Context, key flightKey, f *flight, log logger.Logger, fn func(ctx context.Context) (string, error)) {
	f.err = fmt.Errorf("redis: the function of GetOrSet did not return") // it called runtime.Goexit
	defer func() {
		if v := recover(); v != nil {
			f.err = fmt.Errorf("redis: panic in the function of GetOrSet: %s", redactor.String(fmt.Sprint(v)))
			if log != nil {
				log.Error(ctx, "redis.get_or_set", f.err.Error(), "stack", redactor.String(string(debug.Stack())))
			}
		}
		s.mu.Lock()
		s.forget(key, f)
		s.mu.Unlock()
		close(f.done)
		f.cancel()
	}()
	f.out, f.err = fn(ctx)
}

// forget lets the next one start again. It needs the lock.
func (s *flights) forget(key flightKey, f *flight) {
	if s.running[key] == f {
		delete(s.running, key)
	}
}
