package logger

import (
	"encoding"
	"encoding/json"
	"log/slog"
	"reflect"

	"github.com/juanMaAV92/go-utils/redact"
)

// badKey is the name slog gives to an argument without a key.
const badKey = "!BADKEY"

// fields turns the step and the key-value arguments into redacted attributes.
// Like slog, it also accepts slog.Attr values among the arguments.
func (l *logger) fields(step string, args []any) []slog.Attr {
	out := make([]slog.Attr, 0, 1+(len(args)+1)/2)
	out = append(out, slog.String("step", step))
	for i := 0; i < len(args); i++ {
		switch a := args[i].(type) {
		case slog.Attr:
			out = append(out, l.clean(a))
		case string:
			if i+1 == len(args) {
				out = append(out, l.clean(slog.String(badKey, a)))
				break
			}
			i++
			out = append(out, l.clean(slog.Any(a, args[i])))
		default:
			out = append(out, l.clean(slog.Any(badKey, a)))
		}
	}
	return out
}

func (l *logger) clean(a slog.Attr) slog.Attr {
	if l.redactor.IsSensitive(a.Key) {
		return slog.String(a.Key, redact.Placeholder)
	}
	a.Value = a.Value.Resolve()
	switch a.Value.Kind() {
	case slog.KindString:
		a.Value = slog.StringValue(l.redactor.String(a.Value.String()))
	case slog.KindGroup:
		group := a.Value.Group()
		attrs := make([]slog.Attr, len(group))
		for i, g := range group {
			attrs[i] = l.clean(g)
		}
		a.Value = slog.GroupValue(attrs...)
	case slog.KindAny:
		v := a.Value.Any()
		if err, ok := v.(error); ok && isNil(err) {
			a.Value = slog.AnyValue(nil)
		} else if text, ok := asText(v); ok {
			a.Value = slog.StringValue(l.redactor.String(text))
		} else {
			a.Value = slog.AnyValue(l.redactor.Value(v))
		}
	}
	return a
}

// asText returns the text of a value that defines one, such as a uuid.UUID. Without this
// the local format, which is not JSON, would show it with two pairs of quotes.
func asText(v any) (string, bool) {
	t, ok := v.(encoding.TextMarshaler)
	if _, isJSON := v.(json.Marshaler); !ok || isJSON {
		return "", false
	}
	if rv := reflect.ValueOf(v); rv.Kind() == reflect.Pointer && rv.IsNil() {
		return "", false
	}
	text, err := t.MarshalText()
	return string(text), err == nil
}

func isNil(err error) bool {
	v := reflect.ValueOf(err)
	return v.Kind() == reflect.Pointer && v.IsNil()
}
