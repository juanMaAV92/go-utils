package redis

import (
	"errors"
	"fmt"
	"math/rand/v2"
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
	jitter  float64
	source  bool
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

// WithJitter takes a random part off the TTL, up to fraction of it: 0.1 is 10 %. Keys
// written together then do not expire together.
func WithJitter(fraction float64) SetOption { return func(o *setOptions) { o.jitter = fraction } }

// WithSourceOnError makes GetOrSet answer from its function, with a warning in the log,
// if Redis fails. Be sure that the source can stand all the requests.
func WithSourceOnError() SetOption { return func(o *setOptions) { o.source = true } }

// setOnly is newSetOptions for the writes that have no source.
func setOnly(opts []SetOption) (setOptions, error) {
	o, err := newSetOptions(opts...)
	if err == nil && o.source {
		err = errors.New("redis: WithSourceOnError is only for GetOrSet")
	}
	return o, err
}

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
	case !(o.jitter >= 0 && o.jitter <= 1): // also NaN
		return o, fmt.Errorf("redis: a jitter of %v is not between 0 and 1", o.jitter)
	}
	if o.ttl == 0 && !o.persist {
		o.ttl = defaultTTL
	}
	if o.jitter > 0 && !o.persist {
		o.ttl = max(minTTL, o.ttl-time.Duration(rand.Float64()*o.jitter*float64(o.ttl)))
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
