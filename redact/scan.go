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
		if key, ok := r.equalsKey(s, i); ok {
			from, to = equalsValue(s, i, key)
			return "", from, to
		}
	case ':':
		if strings.HasPrefix(s[i:], "://") {
			if from, to, ok := userPassword(s, i+3); ok {
				return "", from, to
			}
			break
		}
		if i > 0 && isKeyByte(s[i-1]) {
			from, to = r.plainPair(s, i)
			return "", from, to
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
			key := unquote(raw)
			if strings.ContainsAny(key, "=:") { // a map by URL: {"/p?token=abc":3}
				if clean := r.String(key); clean != key {
					o.replace(i, end, string(encode(clean)))
				}
			}
			i = after
			if r.keys.match(key) {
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

// equalsKey returns the key before the '=' at i, if it is sensitive.
func (r *Redactor) equalsKey(s string, i int) (key string, ok bool) {
	end := i
	for end > 0 && s[end-1] == ' ' {
		end--
	}
	if end > 0 && isQuote(s[end-1]) {
		end--
		end -= backslashes(s, 0, end)
	}
	key, _, ok = r.keyBefore(s, end)
	return key, ok
}

// keyBefore returns the unquoted key that ends at end and where it starts, if it
// is sensitive.
func (r *Redactor) keyBefore(s string, end int) (key string, start int, ok bool) {
	start = end
	for start > 0 && end-start < maxLookBack && isKeyByte(s[start-1]) {
		start--
	}
	key = s[start:end]
	if key == "" {
		return "", start, false
	}
	if strings.Contains(key, "%") {
		if dec, err := url.QueryUnescape(key); err == nil {
			key = dec
		}
	}
	if r.keys.match(key) {
		return key, start, true
	}
	// Inside a JSON string the key may follow an escape: \u0026token= or \ntoken=.
	if start == 0 || s[start-1] != '\\' {
		return "", start, false
	}
	switch {
	case key[0] == 'u' && len(key) > 5:
		key = key[5:]
	case strings.IndexByte("nrtbf", key[0]) >= 0:
		key = key[1:]
	default:
		return "", start, false
	}
	return key, start, r.keys.match(key)
}

// equalsValue returns the bounds of the value after the '=' at i.
func equalsValue(s string, i int, key string) (from, to int) {
	from = skipBlank(s, i+1)
	if from > i+1 && s[i-1] != ' ' && pairAt(s, from, "=") { // password= user=ana
		return i + 1, i + 1
	}
	return valueAt(s, i, from, key)
}

// plainPair returns the bounds of the value in an unquoted "key: value", as in
// HTTP headers, YAML and the output of %+v. Prose such as "invalid token: expired"
// looks the same, so with a space after the ':' the text around it decides.
// Without a value, to is -1.
func (r *Redactor) plainPair(s string, i int) (from, to int) {
	key, start, ok := r.keyBefore(s, i)
	if !ok {
		return 0, -1
	}
	from = skipBlank(s, i+1)
	if from == len(s) || s[from] == '\n' || s[from] == '\r' {
		return 0, -1
	}
	// Prose is rejected before its value is read. Reading it first would take
	// quadratic time, because a rejected pair does not advance the scan.
	certain := from == i+1 || isHeader(key) || schemeAt(s, from)
	if !certain && afterProse(s, start) {
		return 0, -1
	}
	certain = certain || isCompound(key) || strings.IndexByte("\"'\\{[", s[from]) >= 0
	from, to = valueAt(s, i, from, key)
	if to <= from || !certain && beforeProse(s, to) {
		return 0, -1
	}
	return from, to
}

// isHeader reports whether key is written like an HTTP header.
func isHeader(key string) bool {
	if strings.Contains(key, "-") {
		return true
	}
	for _, name := range []string{"authorization", "cookie"} {
		if endsWithFold(key, name) && isUpper(key[len(key)-len(name)]) {
			return true
		}
	}
	return false
}

// isCompound reports whether key has several words, which prose does not use.
func isCompound(key string) bool {
	for i := 1; i < len(key); i++ {
		if !isWord(key[i]) || startsWord(key, i) && !isUpper(key[i-1]) {
			return true
		}
	}
	return false
}

// afterProse reports whether a word comes before the key that starts at start.
func afterProse(s string, start int) bool {
	i := start
	for i > 0 && s[i-1] == ' ' {
		i--
	}
	if i == 0 || i == start {
		return false
	}
	c := s[i-1]
	return isWord(c) && c != '-' || strings.IndexByte(":.)\"'", c) >= 0
}

// beforeProse reports whether more words, and not another pair, follow the value
// that ends at end.
func beforeProse(s string, end int) bool {
	next := skipBlank(s, end)
	return next > end && next < len(s) && isWord(s[next]) && !pairAt(s, next, "=:")
}

// valueAt returns the bounds of the value at from, for the separator at i.
func valueAt(s string, i, from int, key string) (int, int) {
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
	to := bareEnd(s, from, false)
	if s[from] == '[' || s[from] == '{' {
		return from, to
	}
	word := s[from:to]
	if endsWithFold(key, "cookie") && strings.Contains(word, "=") { // a=1; b=2
		return from, bareEnd(s, from, true)
	}
	auth := endsWithFold(key, "authorization")
	next := skipBlank(s, to)
	if next == to || !isScheme(word) && (!auth || !looksLikeScheme(word)) {
		return from, to
	}
	if auth && pairAt(s, next, "=") {
		if isScheme(word) || isUpper(word[0]) { // Digest username="u", response="r"
			return from, bareEnd(s, from, true)
		}
		return from, to
	}
	return from, bareEnd(s, next, false)
}

// closesOuter tells whether the quote at q ends the surrounding text, as in
// "https://h?token=", or belongs to the value of the separator at i.
func closesOuter(s string, i, q int) bool {
	if q+1 < len(s) && strings.IndexByte(" \t\r\n,:;)]}", s[q+1]) < 0 {
		return false
	}
	return strings.Count(s[max(0, i-maxLookBack):i], s[q:q+1])%2 == 1
}

// bareEnd returns the end of an unquoted value that starts at from. With line
// the value may have spaces and runs to the end of the line.
func bareEnd(s string, from int, line bool) int {
	i := from
	if i < len(s) && (s[i] == '{' || s[i] == '[') {
		i = balancedEnd(s, i)
	}
	closed := i
loop:
	for ; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\n' || c == '\r' || !line && (c <= ' ' || c == '&'):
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
		case !line && (c == ',' || c == ';') && pairAhead(s, i+1):
			break loop
		}
	}
	// Punctuation at the end belongs to the text: "(token=abc), retrying".
	end := i
	for end > closed && strings.IndexByte(",;)]}>'", s[end-1]) >= 0 {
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

// pairAt reports whether a pair such as user=ana starts at i. Base64 may end in
// '=', so the separator needs a value after it.
func pairAt(s string, i int, separators string) bool {
	start := i
	for i < len(s) && i-start < maxLookBack && isKeyByte(s[i]) {
		i++
	}
	if i == start || i == len(s) || strings.IndexByte(separators, s[i]) < 0 {
		return false
	}
	return s[i] == ':' || i+1 < len(s) && s[i+1] > ' ' && s[i+1] != '='
}

func isScheme(s string) bool {
	for _, scheme := range []string{"bearer", "basic", "digest", "negotiate"} {
		if strings.EqualFold(s, scheme) {
			return true
		}
	}
	return false
}

// looksLikeScheme accepts schemes that are not in isScheme, such as Token.
func looksLikeScheme(s string) bool {
	if strings.HasPrefix(s, "AWS4-") {
		return true
	}
	for i := range len(s) {
		if c := s[i] | 0x20; (c < 'a' || c > 'z') && s[i] != '-' {
			return false
		}
	}
	return s != ""
}

// schemeAt reports whether a scheme and a space start at i, as in "Bearer abc".
func schemeAt(s string, i int) bool {
	const longest = len("negotiate")
	word := s[i:min(len(s), i+longest+1)]
	end := strings.IndexAny(word, " \t")
	return end > 0 && isScheme(word[:end])
}

func endsWithFold(s, suffix string) bool {
	return len(s) >= len(suffix) && strings.EqualFold(s[len(s)-len(suffix):], suffix)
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
	if strings.IndexByte(s[i:min(len(s), i+maxAuthority)], '@') < 0 { // most URLs
		return 0, 0, false
	}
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

func skipBlank(s string, i int) int {
	for i < len(s) && (s[i] == ' ' || s[i] == '\t') {
		i++
	}
	return i
}

func isSpace(c byte) bool   { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }
func isQuote(c byte) bool   { return c == '"' || c == '\'' }
func isKeyByte(c byte) bool { return isWord(c) || c == '.' || c == '[' || c == ']' || c == '%' }
