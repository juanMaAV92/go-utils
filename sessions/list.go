package sessions

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"

	"github.com/juanMaAV92/go-utils/redis"
)

var errNoUser = errors.New("sessions: a user is required")

// List returns the open sessions of a user, the newest first. One whose data cannot be
// read as a T comes with empty data and a warning in the log, so that it can be closed.
func List[T any](ctx context.Context, s *Store, userID string) ([]Session[T], error) {
	if userID == "" {
		return nil, errNoUser
	}
	rows, err := s.c.RunRepeatable(ctx, listScript, []string{s.userKey(userID)}, s.sessionKey("")).Slice()
	if err != nil {
		return nil, fmt.Errorf("sessions: list: %w", err)
	}
	out := make([]Session[T], 0, len(rows))
	for _, row := range rows {
		values, _ := row.([]any)
		fields := make([]string, len(values))
		for i, v := range values {
			fields[i], _ = v.(string)
		}
		one, err := parse[T](fields)
		if errors.Is(err, redis.ErrCorrupt) {
			if s.log != nil {
				s.log.Warning(ctx, "sessions.list", err.Error())
			}
		} else if err != nil {
			return nil, err
		}
		out = append(out, one)
	}
	slices.SortFunc(out, func(a, b Session[T]) int { return b.CreatedAt.Compare(a.CreatedAt) })
	return out, nil
}

// RevokeListed closes the session of a user that List showed with this public id. If it
// is not open, or is of another user, the error is ErrNotFound. userID has to be the one
// who asks, not one that came in the request.
func (s *Store) RevokeListed(ctx context.Context, userID, publicID string) error {
	if userID == "" {
		return errNoUser
	}
	if hash, err := hex.DecodeString(publicID); err != nil || len(hash) != 32 {
		return ErrNotFound
	}
	n, err := s.c.RunScript(ctx, revokeListedScript, []string{s.sessionKey(publicID), s.userKey(userID)}, publicID, userID).Int()
	if err != nil {
		return fmt.Errorf("sessions: revoke listed: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// RevokeAll closes all the sessions of a user, for instance after a change of password,
// and returns how many were open.
func (s *Store) RevokeAll(ctx context.Context, userID string) (int, error) {
	if userID == "" {
		return 0, errNoUser
	}
	n, err := s.c.RunScript(ctx, revokeAllScript, []string{s.userKey(userID)}, s.sessionKey("")).Int()
	if err != nil {
		return 0, fmt.Errorf("sessions: revoke all: %w", err)
	}
	return n, nil
}
