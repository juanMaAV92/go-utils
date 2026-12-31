// Package sessions keeps the sessions of the users in Redis. Opening one and closing
// all of a user are atomic: a login at the same time is either closed or stays, never
// half open.
//
// It needs a Redis of a single node, without Cluster.
package sessions

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"time"

	"github.com/juanMaAV92/go-utils/logger"
	"github.com/juanMaAV92/go-utils/redis"
	goredis "github.com/redis/go-redis/v9"
)

// ErrNotFound is for a session that never existed, expired or was closed, and for an id
// that is not valid. Which of them it was is not said on purpose.
var ErrNotFound = errors.New("sessions: not found")

// Store opens, reads and closes sessions. It is safe for concurrent use.
type Store struct {
	c      *redis.Cache
	log    logger.Logger
	prefix string
	idle   time.Duration
	life   time.Duration
	max    int
	err    error // of an option
}

// Option configures New.
type Option func(*Store)

// WithIdleTimeout closes a session after this time without a Touch; default 30 minutes.
func WithIdleTimeout(d time.Duration) Option { return func(s *Store) { s.idle = d } }

// WithMaxLifetime closes a session after this time even if it is in use; default 12
// hours.
func WithMaxLifetime(d time.Duration) Option { return func(s *Store) { s.life = d } }

// WithMaxPerUser closes the oldest session of a user who opens more than n. By default
// there is no maximum.
func WithMaxPerUser(n int) Option {
	return func(s *Store) {
		if s.max = n; n < 1 {
			s.err = fmt.Errorf("sessions: a maximum of %d sessions is not valid", n)
		}
	}
}

// WithPrefix goes in the name of every key, after the prefix of the Cache; default
// "sessions".
func WithPrefix(prefix string) Option { return func(s *Store) { s.prefix = prefix } }

// WithLogger is where List says that it could not read the data of a session.
func WithLogger(log logger.Logger) Option { return func(s *Store) { s.log = log } }

// New returns a Store that uses the connections of c.
func New(c *redis.Cache, opts ...Option) (*Store, error) {
	s := &Store{c: c, prefix: "sessions", idle: 30 * time.Minute, life: 12 * time.Hour}
	for _, opt := range opts {
		opt(s)
	}
	switch {
	case c == nil:
		return nil, errors.New("sessions: a Cache is required")
	case s.err != nil:
		return nil, s.err
	case s.prefix == "":
		return nil, errors.New("sessions: the prefix cannot be empty")
	case s.idle < time.Millisecond || s.life < s.idle:
		return nil, fmt.Errorf("sessions: an idle time of %s with a life of %s is not valid", s.idle, s.life)
	}
	return s, nil
}

// Session is an open session with data of type T.
type Session[T any] struct {
	PublicID  string // to show it and to close it with RevokeListed, not to get in
	UserID    string
	Data      T
	CreatedAt time.Time
	ExpiresAt time.Time // if there is no other Touch
}

// Create opens a session and returns its id, which is the credential of the user: it is
// not stored, so it cannot be recovered. data is kept as JSON.
func (s *Store) Create(ctx context.Context, userID string, data any) (id string, err error) {
	if userID == "" {
		return "", errors.New("sessions: a user is required")
	}
	encoded, err := json.Marshal(data)
	if err != nil {
		return "", &hiddenError{fmt.Sprintf("sessions: a %T cannot be stored as JSON", data), []error{err}}
	}
	secret := make([]byte, idBytes)
	_, _ = rand.Read(secret) // it never fails
	id = base64.RawURLEncoding.EncodeToString(secret)
	public := publicID(id)
	err = s.c.RunRepeatable(ctx, createScript, []string{s.sessionKey(public), s.userKey(userID)},
		public, userID, encoded, s.idle.Milliseconds(), s.life.Milliseconds(), s.max, s.sessionKey("")).Err()
	if err != nil {
		return "", fmt.Errorf("sessions: create: %w", err)
	}
	return id, nil
}

// Get returns the session with this id, or ErrNotFound. It does not extend it: for that
// there is Touch.
func Get[T any](ctx context.Context, s *Store, id string) (Session[T], error) {
	if !validID(id) {
		return Session[T]{}, ErrNotFound
	}
	public := publicID(id)
	fields, err := s.c.RunRepeatable(ctx, getScript, []string{s.sessionKey(public)}, public, s.userKey("")).StringSlice()
	if errors.Is(err, goredis.Nil) {
		return Session[T]{}, ErrNotFound
	}
	if err != nil {
		return Session[T]{}, fmt.Errorf("sessions: get: %w", err)
	}
	return parse[T](fields)
}

// Touch extends a session in use, never past its maximum life. If it is not open the
// error is ErrNotFound.
func (s *Store) Touch(ctx context.Context, id string) error {
	if !validID(id) {
		return ErrNotFound
	}
	public := publicID(id)
	n, err := s.c.RunRepeatable(ctx, touchScript, []string{s.sessionKey(public)}, public, s.userKey(""), s.idle.Milliseconds()).Int()
	if err != nil {
		return fmt.Errorf("sessions: touch: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// Revoke closes the session with this id. It is not an error if it was not open.
func (s *Store) Revoke(ctx context.Context, id string) error {
	if !validID(id) {
		return nil
	}
	public := publicID(id)
	if err := s.c.RunRepeatable(ctx, revokeScript, []string{s.sessionKey(public)}, public, s.userKey("")).Err(); err != nil {
		return fmt.Errorf("sessions: revoke: %w", err)
	}
	return nil
}

func (s *Store) sessionKey(publicID string) string { return s.c.Key(s.prefix + ":s:" + publicID) }
func (s *Store) userKey(userID string) string      { return s.c.Key(s.prefix + ":u:" + userID) }

const idBytes = 32

func validID(id string) bool {
	if len(id) != base64.RawURLEncoding.EncodedLen(idBytes) {
		return false
	}
	_, err := base64.RawURLEncoding.DecodeString(id)
	return err == nil
}

func publicID(id string) string {
	hash := sha256.Sum256([]byte(id))
	return hex.EncodeToString(hash[:])
}

// parse reads the fields that getScript returns. If only the data is wrong, the rest of
// the session is good.
func parse[T any](fields []string) (Session[T], error) {
	if len(fields) != 5 {
		return Session[T]{}, errors.New("sessions: the script gave an unexpected answer")
	}
	start, startErr := strconv.ParseInt(fields[3], 10, 64)
	expires, expiresErr := strconv.ParseInt(fields[4], 10, 64)
	if startErr != nil || expiresErr != nil {
		return Session[T]{}, errors.New("sessions: the script gave an unexpected answer")
	}
	out := Session[T]{PublicID: fields[0], UserID: fields[1], CreatedAt: time.UnixMicro(start), ExpiresAt: time.UnixMilli(expires)}
	if err := json.Unmarshal([]byte(fields[2]), &out.Data); err != nil {
		var zero T
		out.Data = zero
		return out, &hiddenError{fmt.Sprintf("sessions: the data of the session is not a %s", reflect.TypeFor[T]()), []error{redis.ErrCorrupt, err}}
	}
	return out, nil
}

// hiddenError has a cause whose text may show the data of a session.
type hiddenError struct {
	text  string
	cause []error
}

func (e *hiddenError) Error() string   { return e.text }
func (e *hiddenError) Unwrap() []error { return e.cause }
