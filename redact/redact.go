// Package redact hides credentials before they reach a log or a trace.
//
// It works by name: the value of a field called "password" or "accessToken" is
// replaced, wherever that field appears. A credential on its own in the middle
// of a sentence cannot be detected.
package redact

import (
	"bytes"
	"encoding"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"time"
)

// Placeholder replaces every hidden value.
const Placeholder = "[FILTERED]"

// Redactor hides the values of sensitive fields. It is immutable and safe for
// concurrent use. No method modifies its input.
type Redactor struct {
	keys keySet
}

// New returns a Redactor for DefaultKeys plus extraKeys, such as "email".
// Names ignore case, '_' and '-': access_token, accessToken and Access-Token are the same.
// Default names also match at the end of a longer one, such as DB_PASSWORD; extraKeys do not.
func New(extraKeys ...string) *Redactor {
	return &Redactor{keys: newKeySet(extraKeys)}
}

// IsSensitive reports whether the value of a field with this name must be hidden.
func (r *Redactor) IsSensitive(key string) bool { return r.keys.match(key) }

// String hides the values of key=value, key: value and "key": value pairs, even in
// truncated JSON, and the password in scheme://user:password@host. The rest stays the same.
func (r *Redactor) String(s string) string {
	if start := skipSpace(s, 0); start < len(s) && (s[start] == '{' || s[start] == '[') && json.Valid([]byte(s)) {
		return r.scanJSON(s)
	}
	return r.scanText(s)
}

// Body hides credentials in an HTTP body. Unlike String it is strict: a body that
// mentions a sensitive name and is neither JSON nor a form is hidden completely.
func (r *Redactor) Body(b []byte) string {
	s := string(b)
	if json.Valid(b) {
		return r.scanJSON(s)
	}
	if isForm(s) {
		return r.pairs(s, 0)
	}
	// Truncated JSON could spell a name with \u escapes.
	start := skipSpace(s, 0)
	escaped := start < len(s) && (s[start] == '{' || s[start] == '[') && strings.Contains(s, `\u`)
	if escaped || r.keys.match(s) {
		return Placeholder
	}
	return r.scanText(s)
}

func isForm(s string) bool {
	if s == "" || strings.ContainsAny(s, " \t\r\n<>{\"") {
		return false
	}
	for part := range strings.SplitSeq(s, "&") {
		key, _, ok := strings.Cut(part, "=")
		if !ok || key == "" {
			return false
		}
		for i := range len(key) {
			if !isKeyByte(key[i]) && key[i] != '+' {
				return false
			}
		}
	}
	return true
}

// URL hides the sensitive parameters of a URL or path, and its password. In a URL code,
// key, sig and signature are sensitive too.
func (r *Redactor) URL(raw string) string { return r.url(raw, 0) }

func (r *Redactor) url(raw string, depth int) string {
	var prefix string
	if i := strings.Index(raw, "://"); i >= 0 {
		if from, to, ok := userPassword(raw, i+3); ok {
			prefix, raw = raw[:from]+Placeholder, raw[to:]
		} else {
			prefix, raw = raw[:i+3], raw[i+3:]
		}
	}
	rest, fragment, hasFragment := strings.Cut(raw, "#")
	path, query, hasQuery := strings.Cut(rest, "?")
	out := prefix + r.String(path)
	if hasQuery {
		out += "?" + r.pairs(query, depth+1)
	}
	if hasFragment { // OAuth can return tokens in the fragment
		out += "#" + r.pairs(fragment, depth+1)
	}
	return out
}

// pairs hides values in key=value&key=value text with percent encoding, taken from a
// URL or, with depth 0, from a form. depth counts the URLs inside URLs: the third one
// hides its value whole, because following all of them would take quadratic time.
func (r *Redactor) pairs(s string, depth int) string {
	if !strings.Contains(s, "=") {
		return s
	}
	parts := strings.Split(s, "&")
	for i, part := range parts {
		key, value, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		decoded := unescape(value)
		name := unescape(key)
		hide := r.keys.match(name) || r.String(decoded) != decoded
		if depth > 0 && !hide {
			hide = inURL(name) || strings.ContainsAny(decoded, "?#") && (depth == 2 || r.url(decoded, depth) != decoded)
		}
		if hide {
			parts[i] = key + "=" + Placeholder
		}
	}
	return strings.Join(parts, "&")
}

func unescape(s string) string {
	if out, err := url.QueryUnescape(s); err == nil {
		return out
	}
	return s
}

// Query returns a copy of v with the sensitive values hidden, by the names of URL.
func (r *Redactor) Query(v url.Values) url.Values {
	out := r.values(v)
	for name, list := range out {
		if inURL(name) {
			for i := range list {
				list[i] = Placeholder
			}
		}
	}
	return out
}

// Header returns a copy of h with the sensitive values hidden.
func (r *Redactor) Header(h http.Header) http.Header { return r.values(h) }

func (r *Redactor) values(in map[string][]string) map[string][]string {
	if in == nil {
		return nil
	}
	out := make(map[string][]string, len(in))
	for k, list := range in {
		sensitive := r.keys.match(k)
		clean := make([]string, len(list))
		for i, v := range list {
			if sensitive {
				clean[i] = Placeholder
			} else {
				clean[i] = r.String(v)
			}
		}
		out[k] = clean
	}
	return out
}

// Error returns the text of err with its credentials hidden. A nil error, typed
// or not, gives "". An Error method that panics gives Placeholder.
func (r *Redactor) Error(err error) (out string) {
	if err == nil {
		return ""
	}
	if v := reflect.ValueOf(err); v.Kind() == reflect.Pointer && v.IsNil() {
		return ""
	}
	defer func() {
		if recover() != nil {
			out = Placeholder
		}
	}()
	return r.String(err.Error())
}

// Value returns v ready to be logged. Numbers, booleans and times stay the same;
// strings, []byte and errors become redacted strings; anything else becomes
// redacted JSON as a json.RawMessage, or Placeholder if it cannot be serialized.
func (r *Redactor) Value(v any) (out any) {
	switch t := v.(type) {
	case nil, bool, time.Time, time.Duration, json.Number,
		int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64:
		return v
	case string:
		return r.String(t)
	case []byte:
		return r.String(string(t))
	case error:
		return r.Error(t)
	}
	defer func() { // methods of v may panic
		if recover() != nil {
			out = Placeholder
		}
	}()
	if s, ok := textOf(v); ok {
		return r.String(s)
	}
	b := encode(v)
	if b == nil {
		return Placeholder
	}
	return json.RawMessage(r.scanJSON(string(b)))
}

// textOf handles named string types, such as enums. One that knows how to write
// itself is respected, because it may be hiding its value.
func textOf(v any) (string, bool) {
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.String {
		return "", false
	}
	switch t := v.(type) {
	case json.Marshaler, encoding.TextMarshaler:
		return "", false
	case fmt.Stringer:
		return t.String(), true
	}
	return rv.String(), true
}

// encode returns v as JSON without escaping HTML, or nil if it cannot.
func encode(v any) []byte {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if enc.Encode(v) != nil {
		return nil
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n"))
}
