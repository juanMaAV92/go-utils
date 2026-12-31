package postgres

import (
	"context"
	"hash/fnv"
	"slices"
)

// LockTx waits until no other transaction holds any of the keys, and holds them until
// the transaction of ctx ends. It serves to do one thing at a time about something that
// has no row to lock yet, such as "appointments:" + professionalID.
//
// The keys are always taken in the same order, so two calls cannot block each other. Two
// calls in the same transaction can: ask for all the keys at once.
func LockTx(ctx context.Context, keys ...string) error {
	s, err := currentTx(ctx)
	if err != nil || len(keys) == 0 {
		return err
	}
	ids := make([]int64, len(keys))
	for i, key := range keys {
		h := fnv.New64a()
		_, _ = h.Write([]byte(key))
		ids[i] = int64(h.Sum64())
	}
	slices.Sort(ids)
	_, err = Exec(ctx, s.db, "SELECT pg_advisory_xact_lock(id) FROM unnest($1::bigint[]) AS id", slices.Compact(ids))
	return err
}
