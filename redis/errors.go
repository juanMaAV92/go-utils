package redis

import (
	"context"
	"errors"
	"fmt"
	"strings"

	apierrors "github.com/juanMaAV92/go-utils/errors"
	goredis "github.com/redis/go-redis/v9"
)

// Errors of an operation, for errors.Is.
var (
	ErrKeyNotFound = errors.New("redis: key not found")
	ErrKeyNotSet   = errors.New("redis: key not set, the condition was not met") // WithNX or WithXX
	ErrCorrupt     = errors.New("redis: the stored value cannot be read as the requested type")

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
	if err == nil {
		return nil
	}
	err = translate(ctx, operation, err)
	if c.log == nil {
		return err
	}
	if ctx.Err() != nil {
		c.log.Warning(ctx, "redis."+operation, err.Error())
	} else {
		c.log.Error(ctx, "redis."+operation, err.Error())
	}
	return err
}

func translate(ctx context.Context, operation string, err error) error {
	answer, answered := errors.AsType[goredis.Error](err)
	switch {
	case answered:
		return &hiddenError{"redis: " + operation + ": " + safeMessage(answer.Error()), []error{err}}
	case ctx.Err() != nil:
		return fmt.Errorf("redis: %s: %w", operation, ctx.Err())
	case errors.Is(err, goredis.ErrPoolTimeout):
		return fmt.Errorf("%w (%s)", ErrBusy, operation)
	}
	return fmt.Errorf("redis: %s: %w", operation, err)
}

// safeMessages are answers of Redis that never quote a key or an argument.
var safeMessages = []string{
	"WRONGTYPE ", "WRONGPASS ", "NOAUTH ", "OOM ", "LOADING ", "READONLY ", "MISCONF ", "MASTERDOWN ",
	"ERR value is not an integer or out of range", "ERR increment or decrement would overflow",
}

func safeMessage(text string) string {
	for _, safe := range safeMessages {
		if strings.HasPrefix(text, safe) {
			return text
		}
	}
	code, _, _ := strings.Cut(text, " ")
	return "the server answered " + code
}
