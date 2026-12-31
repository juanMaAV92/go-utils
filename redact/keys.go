package redact

import (
	"slices"
	"strings"
	"unicode/utf8"
)

var defaultKeys = []string{
	"password", "passwd", "pwd", "new_password", "old_password", "current_password", "temporary_password",
	"secret", "client_secret", "secret_key", "private_key",
	"token", "access_token", "refresh_token", "id_token", "session_token", "session_id",
	"authorization", "proxy_authorization", "api_key", "x_api_key", "cookie", "set_cookie",
	"secret_access_key", "aws_secret_access_key", "x_amz_signature", "x_amz_credential", "x_amz_security_token",
}

// DefaultKeys returns the names that are always sensitive.
func DefaultKeys() []string { return slices.Clone(defaultKeys) }

// maxFolded bounds the stack buffer used to compare names without allocating.
const maxFolded = 64

// keySet holds sensitive names in folded form: lowercase, without '_' or '-'.
type keySet struct {
	names map[string]struct{}
	// whole is set when a name contains separators, such as "user.email",
	// so it can only match a complete key and not one of its words.
	whole bool
}

func newKeySet(extra []string) keySet {
	ks := keySet{names: make(map[string]struct{}, len(defaultKeys)+len(extra))}
	for _, list := range [][]string{defaultKeys, extra} {
		for _, k := range list {
			f := foldSlow(k)
			if f == "" {
				continue
			}
			ks.names[f] = struct{}{}
			ks.whole = ks.whole || strings.ContainsFunc(f, func(r rune) bool { return r < utf8.RuneSelf && !isWord(byte(r)) })
		}
	}
	return ks
}

// match reports whether key, or one of its words, is sensitive. Words are split
// at any other character, so "db.password" and "user[password]" also match.
func (ks keySet) match(key string) bool {
	if ks.whole {
		if _, ok := ks.names[foldSlow(key)]; ok {
			return true
		}
	}
	for start := 0; start < len(key); {
		end := start
		for end < len(key) && isWord(key[end]) {
			end++
		}
		if end > start && ks.matchWord(key[start:end]) {
			return true
		}
		start = end + 1
	}
	return false
}

func (ks keySet) matchWord(word string) bool {
	var buf [maxFolded]byte
	n := 0
	for i := range len(word) {
		c := word[i]
		switch {
		case c == '_' || c == '-':
			continue
		case c >= utf8.RuneSelf || n == maxFolded:
			_, ok := ks.names[foldSlow(word)]
			return ok
		case 'A' <= c && c <= 'Z':
			c += 'a' - 'A'
		}
		buf[n] = c
		n++
	}
	_, ok := ks.names[string(buf[:n])]
	return ok
}

func foldSlow(s string) string {
	return strings.NewReplacer("_", "", "-", "").Replace(strings.ToLower(s))
}

// isWord accepts letters, digits, '_', '-' and any non-ASCII byte.
func isWord(c byte) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' ||
		c == '_' || c == '-' || c >= utf8.RuneSelf
}
