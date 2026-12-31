package web

import (
	"crypto/sha256"
	"crypto/subtle"
	stderrors "errors"
	"net/http"
	"slices"

	"github.com/juanMaAV92/go-utils/errors"
)

// InternalKey lets in only the requests that carry one of the keys in header. With
// several keys they can be rotated without an outage.
func InternalKey(header string, keys ...string) (Middleware, error) {
	if header == "" || len(keys) == 0 || slices.Contains(keys, "") {
		return nil, stderrors.New("web: InternalKey needs a header and keys that are not empty")
	}
	sums := make([][sha256.Size]byte, len(keys))
	for i, key := range keys {
		sums[i] = sha256.Sum256([]byte(key))
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			got := sha256.Sum256([]byte(r.Header.Get(header)))
			match := 0
			for _, sum := range sums { // all of them: the time must not tell which one matched
				match |= subtle.ConstantTimeCompare(got[:], sum[:])
			}
			if match == 0 {
				WriteError(w, r, nil, errors.ErrUnauthorized())
				return
			}
			next.ServeHTTP(w, r)
		})
	}, nil
}
