package retry

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"syscall"
)

// IsTransient reports whether err may go away by itself: a network timeout or a
// refused or broken connection. A cancellation never does.
//
// An error with a Retryable() bool method anywhere in its chain decides for itself.
func IsTransient(err error) bool {
	if err == nil {
		return false
	}
	if self, ok := errors.AsType[interface {
		error
		Retryable() bool
	}](err); ok {
		return self.Retryable()
	}
	if errors.Is(err, context.Canceled) {
		return false
	}
	if netErr, ok := errors.AsType[net.Error](err); ok && netErr.Timeout() {
		return true
	}
	for _, target := range []error{syscall.ECONNREFUSED, syscall.ECONNRESET, syscall.EPIPE, io.ErrUnexpectedEOF, context.DeadlineExceeded} {
		if errors.Is(err, target) {
			return true
		}
	}
	return false
}

// IsTransientStatus reports whether an HTTP status is worth retrying.
func IsTransientStatus(code int) bool {
	switch code {
	case http.StatusRequestTimeout, http.StatusTooManyRequests,
		http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}
