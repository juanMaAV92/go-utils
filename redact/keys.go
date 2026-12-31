package redact

import (
	"slices"
	"strings"
	"unicode/utf8"
)

var defaultKeys = []string{
	"password", "passwd", "pwd", "new_password", "old_password", "current_password", "temporary_password",
	"password_hash", "passphrase", "credentials", "jwt",
	"secret", "client_secret", "secret_key", "private_key",
	"token", "access_token", "refresh_token", "id_token", "session_token", "session_id",
	"authorization", "proxy_authorization", "api_key", "x_api_key", "cookie", "set_cookie",
	"secret_access_key", "aws_secret_access_key", "x_amz_signature", "x_amz_credential", "x_amz_security_token",
}

// inURL tells whether a name is a credential only in a URL: the code of an OAuth
// callback, or the key and the signature of a link. Elsewhere, as in the code of an
// error, those names are ordinary, and so are longer ones such as country_code.
func inURL(name string) bool {
	switch strings.ToLower(name) {
	case "code", "key", "sig", "signature":
		return true
	}
	return false
}

// defaultFolded holds the default names in folded form, to find them at the end
// of a longer name.
var defaultFolded = func() map[string]struct{} {
	m := make(map[string]struct{}, len(defaultKeys))
	for _, k := range defaultKeys {
		m[foldSlow(k)] = struct{}{}
	}
	return m
}()

// DefaultKeys returns the names that are always sensitive, alone or at the end
// of a longer name such as "db_password".
func DefaultKeys() []string { return slices.Clone(defaultKeys) }

const (
	maxFolded = 64 // bounds the stack buffer used to compare names without allocating
	maxSuffix = 24 // longer than any default name
)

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
		if end > start && (ks.matchWord(key[start:end]) || endsWithDefault(key[start:end])) {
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

// endsWithDefault reports whether the last words of a name are a default one:
// db_password, stripeApiKey, X-Auth-Token. Names in the middle do not count, so
// token_count is fine.
func endsWithDefault(name string) bool {
	var buf [maxSuffix]byte
	n := maxSuffix
	for i := len(name) - 1; i >= 0; i-- {
		c := name[i]
		if c == '_' || c == '-' {
			continue
		}
		if c >= utf8.RuneSelf || n == 0 {
			return false
		}
		n--
		buf[n] = c
		if isUpper(c) {
			buf[n] += 'a' - 'A'
		}
		tail := buf[n:]
		if string(tail) == "password" || string(tail) == "passwd" { // dbpassword
			return true
		}
		if startsWord(name, i) {
			if _, ok := defaultFolded[string(tail)]; ok {
				return true
			}
		}
	}
	return false
}

// startsWord reports whether a word starts at i, as P does in db_password,
// dbPassword and DBPassword.
func startsWord(name string, i int) bool {
	if i == 0 || name[i-1] == '_' || name[i-1] == '-' {
		return true
	}
	return isUpper(name[i]) && (!isUpper(name[i-1]) || i+1 < len(name) && 'a' <= name[i+1] && name[i+1] <= 'z')
}

func isUpper(c byte) bool { return 'A' <= c && c <= 'Z' }

func foldSlow(s string) string {
	return strings.NewReplacer("_", "", "-", "").Replace(strings.ToLower(s))
}

// isWord accepts letters, digits, '_', '-' and any non-ASCII byte.
func isWord(c byte) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' ||
		c == '_' || c == '-' || c >= utf8.RuneSelf
}
