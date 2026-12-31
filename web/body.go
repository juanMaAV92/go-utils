package web

import (
	"encoding/json"
	stderrors "errors"
	"io"
	"mime"
	"net/http"
	"reflect"
	"strings"

	"github.com/juanMaAV92/go-utils/errors"
	"github.com/juanMaAV92/go-utils/validator"
)

// DefaultBodyLimit is what Bind reads at most, unless a BodyLimit says otherwise.
const DefaultBodyLimit = 1 << 20

// JSON writes v. If v cannot be encoded nothing is sent and the error is returned.
func JSON(w http.ResponseWriter, status int, v any) error {
	body, err := json.Marshal(v)
	if err != nil {
		return err
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(body) // it fails only when the client is gone
	return nil
}

// NoContent answers 204.
func NoContent(w http.ResponseWriter) error {
	w.WriteHeader(http.StatusNoContent)
	return nil
}

// Bind decodes the JSON body and validates it with the validator package. Its
// errors are ready to be returned by a Handler: 400, 413, 415 or 422. They name
// the field and never show its value.
func Bind[T any](r *http.Request) (T, error) {
	var out, zero T
	if ct := r.Header.Get("Content-Type"); ct != "" {
		media, _, err := mime.ParseMediaType(ct)
		if err != nil || media != "application/json" && !strings.HasSuffix(media, "+json") {
			return zero, errors.ErrUnsupportedMediaType("the body must be application/json")
		}
	}
	body := r.Body
	if s := stateOf(r.Context()); s == nil || s.limited == nil {
		body = http.MaxBytesReader(nil, r.Body, DefaultBodyLimit)
	}
	dec := json.NewDecoder(body)
	if err := dec.Decode(&out); err != nil {
		return zero, bindError(err)
	}
	if err := dec.Decode(new(json.RawMessage)); err == nil {
		return zero, invalidRequest("the body has more than one JSON document")
	} else if !stderrors.Is(err, io.EOF) {
		return zero, bindError(err)
	}
	v := reflect.ValueOf(&out).Elem()
	if v.Kind() == reflect.Pointer && v.IsNil() {
		return zero, invalidRequest("the body is required")
	}
	if hasRules(v.Type()) {
		if err := validator.New().Validate(out); err != nil {
			return zero, err
		}
	}
	return out, nil
}

// hasRules reports whether the validator accepts t: a struct or a list of them.
func hasRules(t reflect.Type) bool {
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() == reflect.Slice || t.Kind() == reflect.Array {
		t = t.Elem()
		if t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
	}
	return t.Kind() == reflect.Struct
}

func bindError(err error) error {
	var tooLarge *http.MaxBytesError
	var wrongType *json.UnmarshalTypeError
	var syntax *json.SyntaxError
	switch {
	case stderrors.As(err, &tooLarge):
		return errors.ErrRequestEntityTooLarge().WithCause(err)
	case stderrors.Is(err, io.EOF):
		return invalidRequest("the body is required")
	case stderrors.As(err, &wrongType) && wrongType.Field != "":
		return invalidRequest(wrongType.Field + " has the wrong type").WithCause(err)
	case stderrors.As(err, &syntax), stderrors.Is(err, io.ErrUnexpectedEOF):
		return invalidRequest("the body is not valid JSON").WithCause(err)
	}
	return invalidRequest("the body has a value with the wrong format").WithCause(err)
}

func invalidRequest(message string) *errors.ErrorResponse {
	return errors.New(http.StatusBadRequest, errors.InvalidRequestCode, []string{message})
}

// BodyLimit sets how many bytes of the body can be read. The innermost one wins,
// so a route can raise the limit of the whole service.
func BodyLimit(maxBytes int64) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w, r = withState(w, r)
			s := stateOf(r.Context())
			if s.limited == nil || r.Body != s.limited {
				s.body = r.Body
			}
			// The original writer closes the connection when the body is too large.
			s.limited = http.MaxBytesReader(s.w.ResponseWriter, s.body, maxBytes)
			limited := *r
			limited.Body = s.limited
			next.ServeHTTP(w, &limited)
		})
	}
}
