package redis

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	apierrors "github.com/juanMaAV92/go-utils/errors"
	goredis "github.com/redis/go-redis/v9"
)

// Errors of an operation, for errors.Is.
var (
	ErrKeyNotFound = errors.New("redis: key not found")
	ErrKeyNotSet   = errors.New("redis: key not set, the condition was not met") // WithNX or WithXX
	ErrCorrupt     = errors.New("redis: the stored value cannot be read as the requested type")

	// ErrMaybeApplied means that the answer to a write was lost, so nobody knows whether
	// Redis applied it. It is only for those that are not sent again on their own.
	ErrMaybeApplied = errors.New("it may have been applied")

	// ErrBusy means that all the connections were in use for too long. The web
	// package answers it with a 503.
	ErrBusy = fmt.Errorf("redis: no connection available in time: %w", apierrors.ErrServiceUnavailable())
)

// hiddenError has a cause whose text may show keys or values.
type hiddenError struct {
	text  string
	cause []error
}

func (e *hiddenError) Error() string   { return e.text }
func (e *hiddenError) Unwrap() []error { return e.cause }

// fail logs a failure of operation and returns it without keys nor values. It is a
// warning if the caller gave up.
func (c *Cache) fail(ctx context.Context, operation string, err error) error {
	return c.report(ctx, operation, translate(ctx, operation, err))
}

// report is fail for an error that is already translated. What the caller has to expect,
// such as a missing key, is not a failure.
func (c *Cache) report(ctx context.Context, operation string, err error) error {
	if err == nil || c.log == nil || errors.Is(err, ErrKeyNotFound) || errors.Is(err, ErrKeyNotSet) {
		return err
	}
	if ended(ctx) != nil {
		c.log.Warning(ctx, "redis."+operation, err.Error())
	} else {
		c.log.Error(ctx, "redis."+operation, err.Error())
	}
	return err
}

func (c *Cache) warn(ctx context.Context, operation, message string, err error) {
	if c.log != nil {
		c.log.Warning(ctx, "redis."+operation, message, "error", err.Error())
	}
}

// ended is ctx.Err(), but it does not wait for the timer of ctx: go-redis gives its
// deadline to the socket too, which may expire a moment before.
func ended(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
		return context.DeadlineExceeded
	}
	return nil
}

func translate(ctx context.Context, operation string, err error) error {
	if err == nil {
		return nil
	}
	answer, answered := errors.AsType[goredis.Error](err)
	gaveUp := ended(ctx)
	switch {
	case answered:
		return &hiddenError{"redis: " + operation + ": " + safeMessage(answer.Error()), []error{err}}
	case gaveUp != nil:
		if errors.Is(err, ErrMaybeApplied) {
			return fmt.Errorf("redis: %s: %w", operation, &unknownResult{gaveUp})
		}
		return fmt.Errorf("redis: %s: %w", operation, gaveUp)
	case errors.Is(err, goredis.ErrPoolTimeout):
		return fmt.Errorf("%w (%s)", ErrBusy, operation)
	}
	return fmt.Errorf("redis: %s: %w", operation, err)
}

// safeMessages are answers of Redis that never quote a key or an argument.
var safeMessages = []string{
	"NOSCRIPT ", // go-redis looks for it
	"WRONGTYPE ", "WRONGPASS ", "NOAUTH ", "OOM ", "LOADING ", "READONLY ", "MISCONF ", "MASTERDOWN ",
	"ERR value is not an integer or out of range", "ERR increment or decrement would overflow",
}

func isSafe(text string) bool {
	return slices.ContainsFunc(safeMessages, func(safe string) bool { return strings.HasPrefix(text, safe) })
}

// hideHook changes the errors of the server that may quote an argument, before the
// traces see them. It has to be added after the one of the traces.
type hideHook struct{}

func (hideHook) DialHook(next goredis.DialHook) goredis.DialHook { return next }

func (hideHook) ProcessHook(next goredis.ProcessHook) goredis.ProcessHook {
	return func(ctx context.Context, cmd goredis.Cmder) error { return hide(next(ctx, cmd)) }
}

func (hideHook) ProcessPipelineHook(next goredis.ProcessPipelineHook) goredis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []goredis.Cmder) error {
		err := hide(next(ctx, cmds))
		for _, cmd := range cmds {
			if e := cmd.Err(); e != nil {
				cmd.SetErr(hide(e))
			}
		}
		return err
	}
}

func hide(err error) error {
	answer, answered := errors.AsType[goredis.Error](err)
	if !answered || errors.Is(err, goredis.Nil) || isSafe(answer.Error()) {
		return err
	}
	return &hiddenError{"redis: " + safeMessage(answer.Error()), []error{err}}
}

func safeMessage(text string) string {
	if isSafe(text) {
		return text
	}
	code, _, _ := strings.Cut(text, " ")
	return "the server answered " + code
}
