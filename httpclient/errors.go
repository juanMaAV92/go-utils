package httpclient

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/juanMaAV92/go-utils/retry"
)

// ErrResponseTooLarge means that the body passed the limit. See WithMaxResponseBytes.
var ErrResponseTooLarge = errors.New("the response is too large")

// StatusError is a response that is not 2xx. Its text leaves the body out, because
// it may have private data.
type StatusError struct {
	Service, Method string
	StatusCode      int
	Header          http.Header
	Body            []byte
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("httpclient: %s %s returned %d", e.Method, e.Service, e.StatusCode)
}

// Retryable tells retry.Do whether the status may go away by itself.
func (e *StatusError) Retryable() bool { return retry.IsTransientStatus(e.StatusCode) }

// RetryAfter returns the wait that the server asked for, or 0.
func (e *StatusError) RetryAfter() time.Duration {
	v := e.Header.Get("Retry-After")
	if seconds, err := strconv.Atoi(v); err == nil && seconds > 0 {
		return time.Duration(min(seconds, 1<<31)) * time.Second
	}
	if at, err := http.ParseTime(v); err == nil {
		return max(0, time.Until(at))
	}
	return 0
}

// requestError is a request without a complete response. The text has the
// credentials hidden; the cause is still there for errors.Is and errors.As.
type requestError struct {
	text string
	err  error
}

func (e *requestError) Error() string { return e.text }
func (e *requestError) Unwrap() error { return e.err }
