package errors

import (
	"encoding/json"
	stderrors "errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestNew(t *testing.T) {
	e := New(http.StatusTeapot, "IM_A_TEAPOT", []string{"short and stout"})
	if e.HttpCode != http.StatusTeapot {
		t.Errorf("HttpCode = %d, want %d", e.HttpCode, http.StatusTeapot)
	}
	if e.Code != "IM_A_TEAPOT" {
		t.Errorf("Code = %q, want \"IM_A_TEAPOT\"", e.Code)
	}
	if len(e.Messages) != 1 || e.Messages[0] != "short and stout" {
		t.Errorf("Messages = %v", e.Messages)
	}
}

func TestErrorInterface(t *testing.T) {
	var err error = ErrNotFound()
	if err.Error() == "" {
		t.Error("Error() should return non-empty string")
	}
}

func TestPredefinedAreFresh(t *testing.T) {
	a := ErrUnauthorized()
	b := ErrUnauthorized()
	if a == b {
		t.Error("predefined constructors should return different pointers")
	}
	a.Messages = []string{"tampered"}
	if b.Messages[0] == "tampered" {
		t.Error("modifying one instance should not affect another")
	}
}

func TestPredefinedWithCustomMessage(t *testing.T) {
	e := ErrNotFound("user not found")
	if e.Messages[0] != "user not found" {
		t.Errorf("got %q, want \"user not found\"", e.Messages[0])
	}
	if e.HttpCode != http.StatusNotFound {
		t.Errorf("HttpCode = %d, want 404", e.HttpCode)
	}
}

func TestWithMessage(t *testing.T) {
	original := ErrBadRequest()
	cloned := original.WithMessage("email is required")

	if cloned.Messages[0] != "email is required" {
		t.Errorf("WithMessage = %q", cloned.Messages[0])
	}
	if original.Messages[0] == "email is required" {
		t.Error("WithMessage should not modify original")
	}
	if cloned.HttpCode != original.HttpCode {
		t.Error("WithMessage should preserve HttpCode")
	}
}

func TestWithMessages(t *testing.T) {
	e := ErrBadRequest().WithMessages([]string{"field a", "field b"})
	if len(e.Messages) != 2 {
		t.Errorf("WithMessages len = %d, want 2", len(e.Messages))
	}
}

func TestAllPredefinedHaveCorrectStatusCodes(t *testing.T) {
	cases := []struct {
		name string
		err  *ErrorResponse
		code int
	}{
		{"BadRequest", ErrBadRequest(), http.StatusBadRequest},
		{"Unauthorized", ErrUnauthorized(), http.StatusUnauthorized},
		{"Forbidden", ErrForbidden(), http.StatusForbidden},
		{"NotFound", ErrNotFound(), http.StatusNotFound},
		{"MethodNotAllowed", ErrMethodNotAllowed(), http.StatusMethodNotAllowed},
		{"RequestTimeout", ErrRequestTimeout(), http.StatusRequestTimeout},
		{"TooManyRequests", ErrTooManyRequests(), http.StatusTooManyRequests},
		{"RequestEntityTooLarge", ErrRequestEntityTooLarge(), http.StatusRequestEntityTooLarge},
		{"UnsupportedMediaType", ErrUnsupportedMediaType(), http.StatusUnsupportedMediaType},
		{"Conflict", ErrConflict(), http.StatusConflict},
		{"Unprocessable", ErrUnprocessable(), http.StatusUnprocessableEntity},
		{"InternalServer", ErrInternalServer(), http.StatusInternalServerError},
		{"BadGateway", ErrBadGateway(), http.StatusBadGateway},
		{"ServiceUnavailable", ErrServiceUnavailable(), http.StatusServiceUnavailable},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if c.err.HttpCode != c.code {
				t.Errorf("%s: HttpCode = %d, want %d", c.name, c.err.HttpCode, c.code)
			}
			if c.err.Code == "" {
				t.Errorf("%s: Code is empty", c.name)
			}
			if len(c.err.Messages) == 0 {
				t.Errorf("%s: Messages is empty", c.name)
			}
		})
	}
}

func TestWithCause_KeepsCause(t *testing.T) {
	original := ErrInternalServer()
	err := original.WithCause(io.EOF)
	if !stderrors.Is(err, io.EOF) {
		t.Error("errors.Is should find the cause")
	}
	if original.Unwrap() != nil {
		t.Error("WithCause should not modify the original")
	}
}

func TestWithCause_NeverInJSON(t *testing.T) {
	b, err := json.Marshal(ErrInternalServer().WithCause(stderrors.New("dsn secreto")))
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"code":"INTERNAL_ERROR","messages":["internal server error"]}`; string(b) != want {
		t.Errorf("got %s, want %s", b, want)
	}
}

func TestError_IncludesCause(t *testing.T) {
	const base = "HTTP_STATUS=404 CODE=NOT_FOUND MESSAGES=[not found]"
	if got := ErrNotFound().Error(); got != base {
		t.Errorf("without cause: got %q", got)
	}
	if got := ErrNotFound().WithCause(io.EOF).Error(); got != base+" CAUSE=EOF" {
		t.Errorf("with cause: got %q", got)
	}
}

func TestWithMessage_KeepsCause(t *testing.T) {
	err := ErrInternalServer().WithCause(io.EOF)
	if !stderrors.Is(err.WithMessage("x"), io.EOF) || !stderrors.Is(err.WithMessages([]string{"x"}), io.EOF) {
		t.Error("the cause was lost")
	}
}

func TestNewCodes(t *testing.T) {
	if e := ErrConflict(); e.Code != "CONFLICT" || !strings.Contains(e.Messages[0], "conflict") {
		t.Errorf("got %+v", e)
	}
	if e := ErrUnprocessable(); e.Code != "UNPROCESSABLE_ENTITY" || e.Messages[0] != "unprocessable entity" {
		t.Errorf("got %+v", e)
	}
}

// The codes are part of the API that clients see: they must not change.
func TestCodesAreStable(t *testing.T) {
	for want, err := range map[string]*ErrorResponse{
		"BAD_REQUEST":              ErrBadRequest(),
		"UNAUTHORIZED":             ErrUnauthorized(),
		"FORBIDDEN":                ErrForbidden(),
		"NOT_FOUND":                ErrNotFound(),
		"METHOD_NOT_ALLOWED":       ErrMethodNotAllowed(),
		"REQUEST_TIMEOUT":          ErrRequestTimeout(),
		"CONFLICT":                 ErrConflict(),
		"REQUEST_ENTITY_TOO_LARGE": ErrRequestEntityTooLarge(),
		"UNSUPPORTED_MEDIA_TYPE":   ErrUnsupportedMediaType(),
		"UNPROCESSABLE_ENTITY":     ErrUnprocessable(),
		"TOO_MANY_REQUESTS":        ErrTooManyRequests(),
		"INTERNAL_ERROR":           ErrInternalServer(),
		"BAD_GATEWAY":              ErrBadGateway(),
		"SERVICE_UNAVAILABLE":      ErrServiceUnavailable(),
		"GATEWAY_TIMEOUT":          ErrGatewayTimeout(),
	} {
		if err.ErrorCode() != want || err.ErrorHTTPCode() != err.HttpCode || len(err.ErrorMessages()) != 1 {
			t.Errorf("got %+v, want code %s", err, want)
		}
	}
	if ValidationErrorCode != "VALIDATION_FAILED" || InvalidRequestCode != "INVALID_REQUEST_BODY" {
		t.Errorf("got %s, %s", ValidationErrorCode, InvalidRequestCode)
	}
}

func TestNilErrorResponse(t *testing.T) {
	var e *ErrorResponse
	if e.Error() == "" || e.Unwrap() != nil {
		t.Errorf("got %q, %v", e.Error(), e.Unwrap())
	}
}

func TestFromStatus(t *testing.T) {
	for _, want := range []*ErrorResponse{
		ErrBadRequest(), ErrUnauthorized(), ErrForbidden(), ErrNotFound(), ErrMethodNotAllowed(), ErrRequestTimeout(), ErrConflict(), ErrRequestEntityTooLarge(),
		ErrUnsupportedMediaType(), ErrUnprocessable(), ErrTooManyRequests(), ErrInternalServer(), ErrBadGateway(), ErrServiceUnavailable(), ErrGatewayTimeout(),
		New(418, "418", []string{"I'm a teapot"}),
	} {
		if got := FromStatus(want.HttpCode); got.Error() != want.Error() {
			t.Errorf("got %v, want %v", got, want)
		}
	}
}

func TestDetails(t *testing.T) {
	plain := New(409, "USER_VERSION_CONFLICT", []string{"changed"})
	detailed := plain.WithDetails(map[string]any{"current_version": 3})
	for want, e := range map[string]*ErrorResponse{
		`{"code":"USER_VERSION_CONFLICT","messages":["changed"]}`:                                 plain,
		`{"code":"USER_VERSION_CONFLICT","messages":["changed"],"details":{"current_version":3}}`: detailed.WithCause(io.EOF),
	} {
		got, err := json.Marshal(e)
		if err != nil || string(got) != want {
			t.Errorf("got %s, %v, want %s", got, err, want)
		}
	}
}
