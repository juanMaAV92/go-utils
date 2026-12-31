package redact

import (
	"encoding/json"
	"net/url"
	"strings"
)

// These limits keep hostile input from making the scanner quadratic.
const (
	maxLookBack  = 256  // how far to walk back for a key or a quote
	maxAuthority = 2048 // how far to look for the '@' of a URL
	maxNested    = 32   // credentials inside a hidden part before hiding all the rest
)

// output copies the text around the hidden parts. It allocates only when
// something is hidden.
type output struct {
	src  string
	last int
	b    strings.Builder
}

func (o *output) replace(from, to int, parts ...string) {
	o.b.WriteString(o.src[o.last:from])
	for _, p := range parts {
		o.b.WriteString(p)
	}
	o.last = to
}

func (o *output) String() string {
	if o.last == 0 {
		return o.src
	}
	o.b.WriteString(o.src[o.last:])
	return o.b.String()
}

// scanText hides values in text that is not a complete JSON document: messages,
// truncated bodies, JSON inside other text. It looks for a key only when it meets
// a separator.
func (r *Redactor) scanText(s string) string {
	o := output{src: s}
	for i := 0; i < len(s); i++ {
		quote, from, to := r.secretAt(s, i)
		if to < 0 {
			continue
		}
		// With unbalanced quotes a hidden part could end in the middle of another
		// credential, so it grows until it covers every pair that starts inside.
		nested := 0
		for i++; i < to; i++ {
			_, _, end := r.secretAt(s, i)
			if end < 0 {
				continue
			}
			to = max(to, end)
			if nested++; nested == maxNested {
				to = len(s)
				break
			}
		}
		o.replace(from, to, quote, Placeholder, quote)
		i = max(i, to) - 1
	}
	return o.String()
}

// secretAt returns the bounds of the secret that belongs to the separator at i,
// and the quotes its placeholder needs. Without a secret, to is -1.
func (r *Redactor) secretAt(s string, i int) (quote string, from, to int) {
	switch s[i] {
	case '=':
		if r.equalsKey(s, i) {
			from, to = equalsValue(s, i)
			return "", from, to
		}
	case ':':
		if strings.HasPrefix(s[i:], "://") {
			if from, to, ok := userPassword(s, i+3); ok {
				return "", from, to
			}
			break
		}
		if quote, ok := r.quotedKey(s, i); ok {
			if from, to = colonValue(s, i); to > from {
				return quote, from, to
			}
		}
	}
	return "", 0, -1
}

// scanJSON hides values in a valid JSON document, keeping its order, spacing
// and numbers.
func (r *Redactor) scanJSON(s string) string {
	o := output{src: s}
	for i := 0; i < len(s); i++ {
		if s[i] != '"' {
			continue
		}
		end := stringEnd(s, i+1, '"', 0)
		raw := s[i:end]
		after := skipSpace(s, end)
		if after < len(s) && s[after] == ':' {
			i = after
			if r.keys.match(unquote(raw)) {
				from, to := colonValue(s, after)
				o.replace(from, to, `"`, Placeholder, `"`)
				i = to - 1
			}
			continue
		}
		text := unquote(raw)
		if clean := r.String(text); clean != text {
			o.replace(i, end, string(encode(clean)))
		}
		i = end - 1
	}
	return o.String()
}

// unquote decodes a JSON string, quotes included.
func unquote(raw string) string {
	inner := strings.TrimSuffix(strings.TrimPrefix(raw, `"`), `"`)
	if !strings.Contains(inner, `\`) {
		return inner
	}
	var out string
	if json.Unmarshal([]byte(`"`+inner+`"`), &out) != nil {
		return inner
	}
	return out
}

// equalsKey reports whether the key before the '=' at i is sensitive.
func (r *Redactor) equalsKey(s string, i int) bool {
	end := i
	for end > 0 && s[end-1] == ' ' {
		end--
	}
	if end > 0 && isQuote(s[end-1]) {
		end--
		end -= backslashes(s, 0, end)
	}
	start := end
	for start > 0 && end-start < maxLookBack && isKeyByte(s[start-1]) {
		start--
	}
	key := s[start:end]
	if key == "" {
		return false
	}
	if strings.Contains(key, "%") {
		if dec, err := url.QueryUnescape(key); err == nil {
			key = dec
		}
	}
	if r.keys.match(key) {
		return true
	}
	// Inside a JSON string the key may follow an escape: \u0026token= or \ntoken=.
	if start == 0 || s[start-1] != '\\' {
		return false
	}
	switch {
	case key[0] == 'u' && len(key) > 5:
		return r.keys.match(key[5:])
	case strings.IndexByte("nrtbf", key[0]) >= 0:
		return r.keys.match(key[1:])
	}
	return false
}

// equalsValue returns the bounds of the value after the '=' at i.
func equalsValue(s string, i int) (from, to int) {
	from = i + 1
	if i > 0 && s[i-1] == ' ' {
		for from < len(s) && s[from] == ' ' {
			from++
		}
	}
	if from == len(s) {
		return from, from
	}
	n := 0
	for from+n < len(s) && s[from+n] == '\\' {
		n++
	}
	if q := from + n; q < len(s) && isQuote(s[q]) {
		if closesOuter(s, i, q) {
			return from, from
		}
		return from, stringEnd(s, q+1, s[q], n)
	}
	to = bareEnd(s, from)
	if isScheme(s[from:to]) {
		next := to
		for next < len(s) && s[next] == ' ' {
			next++
		}
		if next > to {
			to = bareEnd(s, next)
		}
	}
	return from, to
}

// closesOuter tells whether the quote at q ends the surrounding text, as in
// "https://h?token=", or belongs to the value of the separator at i.
func closesOuter(s string, i, q int) bool {
	if q+1 < len(s) && strings.IndexByte(" \t\r\n,:;)]}", s[q+1]) < 0 {
		return false
	}
	return strings.Count(s[max(0, i-maxLookBack):i], s[q:q+1])%2 == 1
}

// bareEnd returns the end of an unquoted value that starts at from.
func bareEnd(s string, from int) int {
	i := from
	if i < len(s) && (s[i] == '{' || s[i] == '[') {
		i = balancedEnd(s, i)
	}
loop:
	for ; i < len(s); i++ {
		switch c := s[i]; {
		case c <= ' ' || c == '&':
			break loop
		case c == '"':
			if closesOuter(s, i, i) {
				break loop
			}
			i = stringEnd(s, i+1, '"', 0) - 1
		case c == '\\':
			next := i
			for next < len(s) && s[next] == '\\' {
				next++
			}
			if strings.HasPrefix(s[next:], "u0026") {
				break loop
			}
			if strings.HasPrefix(s[next:], `"`) {
				if closesOuter(s, i, next) {
					break loop
				}
				next = stringEnd(s, next+1, '"', next-i)
			}
			i = next - 1
		case (c == ',' || c == ';') && pairAhead(s, i+1):
			break loop
		}
	}
	// Punctuation at the end belongs to the text: "(token=abc), retrying".
	end := i
	for end > from && s[from:end] != Placeholder && strings.IndexByte(",;)]}>'", s[end-1]) >= 0 {
		end--
	}
	if end == from {
		return i
	}
	return end
}

func pairAhead(s string, i int) bool {
	start := i
	for i < len(s) && i-start < maxLookBack && isKeyByte(s[i]) {
		i++
	}
	return i > start && i < len(s) && s[i] == '='
}

func isScheme(s string) bool {
	return strings.EqualFold(s, "bearer") || strings.EqualFold(s, "basic") ||
		strings.EqualFold(s, "digest") || strings.EqualFold(s, "negotiate")
}

// quotedKey reports whether the ':' at i follows a sensitive quoted key, and
// returns the quote that closes it, escapes included.
func (r *Redactor) quotedKey(s string, i int) (quote string, ok bool) {
	end := i
	for end > 0 && isSpace(s[end-1]) {
		end--
	}
	if end == 0 || !isQuote(s[end-1]) {
		return "", false
	}
	keyEnd := end - 1 - backslashes(s, 0, end-1)
	low := max(0, keyEnd-maxLookBack)
	open := strings.LastIndexByte(s[low:keyEnd], s[end-1])
	if open < 0 {
		return "", false
	}
	key := unquote(s[low+open+1 : keyEnd])
	// Not a field name but a quoted text that mentions one: "/p?token=abc": EOF.
	if strings.ContainsAny(key, "=/?&:") {
		return "", false
	}
	return s[keyEnd:end], r.keys.match(key)
}

// colonValue returns the bounds of the JSON value after the ':' at i.
func colonValue(s string, i int) (from, to int) {
	from = skipSpace(s, i+1)
	n := 0
	for from+n < len(s) && s[from+n] == '\\' {
		n++
	}
	if q := from + n; q < len(s) && isQuote(s[q]) {
		return from, stringEnd(s, q+1, s[q], n)
	}
	if from < len(s) && (s[from] == '{' || s[from] == '[') {
		return from, balancedEnd(s, from)
	}
	to = from
	for to < len(s) && !isSpace(s[to]) && strings.IndexByte(",}]", s[to]) < 0 {
		if s[to] != '"' {
			to++
			continue
		}
		// Not JSON any more: a quote in the middle of a bare value.
		n := backslashes(s, from, to)
		if closesOuter(s, i, to) {
			return from, to - n
		}
		to = stringEnd(s, to+1, '"', n)
	}
	return from, to
}

// stringEnd returns the position after the quote that closes a string whose
// opening quote had n backslashes. JSON inside a JSON string has n = 1, one more
// level has n = 3. Without a closing quote the string runs to the end.
func stringEnd(s string, start int, quote byte, n int) int {
	for i := start; ; i++ {
		next := strings.IndexByte(s[i:], quote)
		if next < 0 {
			return len(s)
		}
		i += next
		run := backslashes(s, start, i)
		if run < n { // the quote of an outer level: the text was cut here
			return i - run
		}
		if extra := run - n; extra%(2*(n+1)) == 0 {
			return i + 1
		}
	}
}

// balancedEnd returns the position after the bracket that closes the one at i,
// or the end of the text.
func balancedEnd(s string, i int) int {
	depth := 0
	for ; i < len(s); i++ {
		switch s[i] {
		case '{', '[':
			depth++
		case '}', ']':
			if depth--; depth == 0 {
				return i + 1
			}
		case '"':
			i = stringEnd(s, i+1, '"', backslashes(s, 0, i)) - 1
		}
	}
	return len(s)
}

// userPassword finds the password in the "user:password@host" that starts at i.
func userPassword(s string, i int) (from, to int, ok bool) {
	end := i
	for end < len(s) && end-i < maxAuthority && s[end] > ' ' && strings.IndexByte("\"<>`", s[end]) < 0 {
		end++
	}
	rest := s[i:end]
	colon := strings.IndexByte(rest, ':')
	if colon < 0 || strings.HasPrefix(rest, "[") {
		return 0, 0, false
	}
	host := len(rest)
	if j := strings.IndexAny(rest, "/?#"); j >= 0 {
		host = j
	}
	if colon > host {
		return 0, 0, false
	}
	at := strings.LastIndexByte(rest[:host], '@')
	if at < 0 {
		// A password with a raw '/', '?' or '#' hides the '@' behind it. A port does not.
		if strings.Trim(rest[colon+1:host], "0123456789") == "" {
			return 0, 0, false
		}
		at = strings.LastIndexByte(rest, '@')
	}
	if at <= colon {
		return 0, 0, false
	}
	return i + colon + 1, i + at, true
}

// backslashes counts the backslashes right before i, without going below low.
func backslashes(s string, low, i int) int {
	n := 0
	for i-n > low && s[i-n-1] == '\\' {
		n++
	}
	return n
}

func skipSpace(s string, i int) int {
	for i < len(s) && isSpace(s[i]) {
		i++
	}
	return i
}

func isSpace(c byte) bool   { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }
func isQuote(c byte) bool   { return c == '"' || c == '\'' }
func isKeyByte(c byte) bool { return isWord(c) || c == '.' || c == '[' || c == ']' || c == '%' }
