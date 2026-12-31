package redis

import (
	"errors"
	"fmt"
	"time"
)

const (
	defaultTTL = 7 * 24 * time.Hour
	minTTL     = time.Millisecond // the precision of Redis
)

type setOptions struct {
	ttl     time.Duration // 0 is the default
	ttlErr  error
	persist bool
	nx, xx  bool
	keepTTL bool
}

// SetOption configures a write.
type SetOption func(*setOptions)

// WithTTL says when the key expires; the default is 7 days. Less than a millisecond is
// an error: for a key that does not expire there is WithPersist.
func WithTTL(ttl time.Duration) SetOption {
	return func(o *setOptions) { o.ttl, o.ttlErr, o.persist = ttl, checkTTL(ttl), false }
}

// WithPersist makes a key that never expires.
func WithPersist() SetOption {
	return func(o *setOptions) { o.ttl, o.ttlErr, o.persist = 0, nil, true }
}

// WithKeepTTL leaves the expiry that the key already has. It wins over WithTTL.
func WithKeepTTL() SetOption { return func(o *setOptions) { o.keepTTL = true } }

// WithNX writes only if the key does not exist. If it does, the error is ErrKeyNotSet.
func WithNX() SetOption { return func(o *setOptions) { o.nx = true } }

// WithXX writes only if the key exists. If it does not, the error is ErrKeyNotSet.
func WithXX() SetOption { return func(o *setOptions) { o.xx = true } }

func newSetOptions(opts ...SetOption) (setOptions, error) {
	var o setOptions
	for _, opt := range opts {
		opt(&o)
	}
	switch {
	case o.ttlErr != nil:
		return o, o.ttlErr
	case o.nx && o.xx:
		return o, errors.New("redis: WithNX and WithXX exclude each other")
	}
	if o.ttl == 0 && !o.persist {
		o.ttl = defaultTTL
	}
	return o, nil
}

func checkTTL(ttl time.Duration) error {
	if ttl < minTTL {
		return fmt.Errorf("redis: a TTL of %s is not valid", ttl)
	}
	return nil
}

type getOptions struct{ remove bool }

// GetOption configures Get.
type GetOption func(*getOptions)

// WithDeleteAfterGet reads and deletes in one operation, for one-time codes: only one
// reader gets the value.
func WithDeleteAfterGet() GetOption { return func(o *getOptions) { o.remove = true } }
