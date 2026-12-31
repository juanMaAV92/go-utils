package redact

import (
	"crypto/sha256"
	"encoding/hex"
)

// Fingerprint returns a short code to follow a secret id, such as a session, in
// the logs without showing it. Use it only for random ids: whoever has the code
// of an email or a document can find it by trying values.
func Fingerprint(id string) string {
	if id == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(id))
	return hex.EncodeToString(sum[:6])
}
