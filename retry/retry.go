// Package retry repeats operations that fail for a passing reason.
//
// Use it only for operations that can run twice without a double effect.
package retry

import (
	"context"
	"errors"
	"math/rand/v2"
	"time"
)

// Policy says how many times to try and how long to wait. Zero fields take their default.
type Policy struct {
	Attempts  int                  // total, the first one included; default 3
	BaseDelay time.Duration        // before the first retry; default 100ms
	MaxDelay  time.Duration        // default 10s
	Factor    float64              // growth of each wait; default 2
	Retryable func(err error) bool // default IsTransient
}

func (p Policy) withDefaults() Policy {
	if p.Attempts <= 0 {
		p.Attempts = 3
	}
	if p.BaseDelay <= 0 {
		p.BaseDelay = 100 * time.Millisecond
	}
	if p.MaxDelay <= 0 {
		p.MaxDelay = 10 * time.Second
	}
	if p.Factor <= 0 {
		p.Factor = 2
	}
	if p.Retryable == nil {
		p.Retryable = IsTransient
	}
	return p
}

// Do calls fn until it succeeds, fails with an error that is not retryable, or
// runs out of attempts, and returns its last error. Each wait is random between
// half and all of the exponential delay.
//
// An error with a RetryAfter() time.Duration method anywhere in its chain sets the
// shortest wait. If that is more than MaxDelay, Do returns the error at once.
//
// It stops when ctx ends, and does not start a wait that would outlast the
// deadline of ctx: it returns the last error at once.
func Do[T any](ctx context.Context, p Policy, fn func(ctx context.Context) (T, error)) (T, error) {
	var zero T
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	p = p.withDefaults()
	delay := min(p.BaseDelay, p.MaxDelay)
	for attempt := 1; ; attempt++ {
		out, err := fn(ctx)
		if err == nil {
			return out, nil
		}
		if attempt == p.Attempts || ctx.Err() != nil || !p.Retryable(err) {
			return zero, err
		}
		wait := delay/2 + rand.N(delay/2+1)
		var hint interface{ RetryAfter() time.Duration }
		if errors.As(err, &hint) {
			if after := hint.RetryAfter(); after > p.MaxDelay {
				return zero, err
			} else if after > wait {
				wait = after
			}
		}
		if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= wait {
			return zero, err
		}
		timer := time.NewTimer(wait)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return zero, errors.Join(ctx.Err(), err)
		}
		delay = time.Duration(min(float64(delay)*p.Factor, float64(p.MaxDelay)))
	}
}
