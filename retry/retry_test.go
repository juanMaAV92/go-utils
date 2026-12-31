package retry

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

var errTransient = &net.OpError{Op: "read", Err: os.NewSyscallError("read", syscall.ECONNRESET)}

// failing returns a function that fails with err the first n times, and its call counter.
func failing(n int, err error) (func(context.Context) (string, error), *int) {
	calls := new(0)
	return func(context.Context) (string, error) {
		if *calls++; *calls <= n {
			return "", err
		}
		return "ok", nil
	}, calls
}

func TestDo_SucceedsAfterTransient(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		fn, calls := failing(2, errTransient)
		got, err := Do(t.Context(), Policy{}, fn)
		if err != nil || got != "ok" || *calls != 3 {
			t.Errorf("got %q, %v after %d calls", got, err, *calls)
		}
		if d := time.Since(start); d < 150*time.Millisecond || d > 300*time.Millisecond {
			t.Errorf("waited %s, want between 150ms and 300ms", d)
		}
	})
}

func TestDo_StopsOnPermanent(t *testing.T) {
	permanent := errors.New("bad request")
	fn, calls := failing(9, permanent)
	if _, err := Do(t.Context(), Policy{}, fn); err != permanent || *calls != 1 {
		t.Errorf("got %v after %d calls", err, *calls)
	}
}

func TestDo_ExhaustsAttempts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fn, calls := failing(9, errTransient)
		if _, err := Do(t.Context(), Policy{}, fn); err != error(errTransient) || *calls != 3 {
			t.Errorf("got %v after %d calls", err, *calls)
		}
	})
}

func TestDo_CustomRetryable(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		fn, calls := failing(1, io.EOF)
		p := Policy{Attempts: 2, Retryable: func(err error) bool { return errors.Is(err, io.EOF) }}
		if got, err := Do(t.Context(), p, fn); err != nil || got != "ok" || *calls != 2 {
			t.Errorf("got %q, %v after %d calls", got, err, *calls)
		}
	})
}

func TestDo_ContextCancelledWhileWaiting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(10*time.Millisecond, cancel)
		start := time.Now()
		fn, calls := failing(9, errTransient)
		_, err := Do(ctx, Policy{BaseDelay: time.Second}, fn)
		if d := time.Since(start); d != 10*time.Millisecond || *calls != 1 {
			t.Errorf("returned after %s and %d calls", d, *calls)
		}
		if !errors.Is(err, context.Canceled) || !errors.Is(err, syscall.ECONNRESET) {
			t.Errorf("want both the cancellation and the last error, got %v", err)
		}
	})
}

func TestDo_WaitDoesNotFitDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		defer cancel()
		start := time.Now()
		fn, calls := failing(9, errTransient)
		_, err := Do(ctx, Policy{BaseDelay: time.Second}, fn)
		if time.Since(start) != 0 || *calls != 1 || err != error(errTransient) {
			t.Errorf("got %v after %s and %d calls", err, time.Since(start), *calls)
		}
	})
}

func TestDo_AlreadyCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	fn, calls := failing(0, nil)
	if _, err := Do(ctx, Policy{}, fn); !errors.Is(err, context.Canceled) || *calls != 0 {
		t.Errorf("got %v after %d calls", err, *calls)
	}
}

func TestDo_DelayIsCapped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var last time.Time
		n := 0
		_, _ = Do(t.Context(), Policy{Attempts: 6, BaseDelay: time.Second, MaxDelay: 2 * time.Second}, func(context.Context) (int, error) {
			n++
			if d := time.Since(last); n > 1 && (d > 2*time.Second || d < 500*time.Millisecond) {
				t.Errorf("wait %d was %s", n-1, d)
			}
			last = time.Now()
			return 0, errTransient
		})
		if n != 6 {
			t.Errorf("got %d calls, want 6", n)
		}
	})
}

type decided bool

func (decided) Error() string     { return "decided" }
func (d decided) Retryable() bool { return bool(d) }

func TestIsTransient(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"plain", errors.New("x"), false},
		{"timeout", &net.DNSError{IsTimeout: true}, true},
		{"unknown host", &net.DNSError{IsNotFound: true}, false},
		{"refused", os.NewSyscallError("connect", syscall.ECONNREFUSED), true},
		{"reset", errTransient, true},
		{"broken pipe", syscall.EPIPE, true},
		{"cut response", fmt.Errorf("read body: %w", io.ErrUnexpectedEOF), true},
		{"attempt deadline", context.DeadlineExceeded, true},
		{"cancelled", context.Canceled, false},
		{"cancelled request", &url.Error{Op: "Get", Err: context.Canceled}, false},
		{"says yes", fmt.Errorf("wrap: %w", decided(true)), true},
		{"says no", errors.Join(decided(false), syscall.ECONNRESET), false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := IsTransient(c.err); got != c.want {
				t.Errorf("got %v, want %v", got, c.want)
			}
		})
	}
}

func TestIsTransientStatus(t *testing.T) {
	for code, want := range map[int]bool{408: true, 429: true, 502: true, 503: true, 504: true, 200: false, 400: false, 404: false, 409: false, 500: false} {
		if got := IsTransientStatus(code); got != want {
			t.Errorf("%d: got %v, want %v", code, got, want)
		}
	}
}

type busyError struct{ wait time.Duration }

func (busyError) Error() string               { return "busy" }
func (busyError) Retryable() bool             { return true }
func (e busyError) RetryAfter() time.Duration { return e.wait }

func TestDo_RetryAfter(t *testing.T) {
	for name, c := range map[string]struct {
		wait  time.Duration
		want  time.Duration
		calls int
	}{
		"longer than the delay":     {3 * time.Second, 3 * time.Second, 2},
		"longer than the maximum":   {time.Minute, 0, 1},
		"negative means no opinion": {-time.Second, 100 * time.Millisecond, 2},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				fn, calls := failing(1, fmt.Errorf("call: %w", busyError{c.wait}))
				_, err := Do(t.Context(), Policy{}, fn)
				if *calls != c.calls || (err == nil) != (c.calls == 2) {
					t.Errorf("got %v after %d calls", err, *calls)
				}
				if d := time.Since(start); d < c.want/2 || d > c.want {
					t.Errorf("waited %s, want %s", d, c.want)
				}
			})
		})
	}
}
