package errors

import (
	"fmt"
	"net/http"
	"strconv"
)

// ErrorResponse is a structured HTTP error that implements the error interface.
// HttpCode is excluded from JSON — it is used to set the response status code.
// The cause is internal: it shows up in Error(), for the log, but never in the JSON.
type ErrorResponse struct {
	Code     string   `json:"code"`
	Messages []string `json:"messages,omitempty"`
	// Details has data for the client to act on, such as the current version after a
	// conflict. It is public: never put there what another service answered.
	Details  map[string]any `json:"details,omitempty"`
	HttpCode int            `json:"-"`
	cause    error
}

// New creates a custom ErrorResponse.
func New(httpCode int, code string, messages []string) *ErrorResponse {
	return &ErrorResponse{
		HttpCode: httpCode,
		Code:     code,
		Messages: messages,
	}
}

func (e *ErrorResponse) Error() string {
	if e == nil {
		return "nil *errors.ErrorResponse"
	}
	s := fmt.Sprintf("HTTP_STATUS=%d CODE=%s MESSAGES=%v", e.HttpCode, e.Code, e.Messages)
	if e.cause != nil {
		s += " CAUSE=" + e.cause.Error()
	}
	return s
}

// Unwrap returns the cause, so errors.Is and errors.As can reach it.
//
// Like Error, it accepts a nil e: a function that returns a nil *ErrorResponse as
// an error gives a value that is not nil.
func (e *ErrorResponse) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.cause
}

func (e *ErrorResponse) ErrorCode() string       { return e.Code }
func (e *ErrorResponse) ErrorMessages() []string { return e.Messages }
func (e *ErrorResponse) ErrorHTTPCode() int      { return e.HttpCode }

// WithCause returns a copy of e that wraps err. The client never sees it.
func (e *ErrorResponse) WithCause(err error) *ErrorResponse {
	c := *e
	c.cause = err
	return &c
}

// WithMessage returns a copy of e with Messages replaced by a single message.
func (e *ErrorResponse) WithMessage(msg string) *ErrorResponse {
	return e.WithMessages([]string{msg})
}

// WithMessages returns a copy of e with Messages replaced.
func (e *ErrorResponse) WithMessages(msgs []string) *ErrorResponse {
	c := *e
	c.Messages = msgs
	return &c
}

// WithDetails returns a copy of e with Details replaced.
func (e *ErrorResponse) WithDetails(details map[string]any) *ErrorResponse {
	c := *e
	c.Details = details
	return &c
}

// Predefined constructors — each call returns a fresh *ErrorResponse.

func ErrBadRequest(messages ...string) *ErrorResponse {
	return &ErrorResponse{HttpCode: http.StatusBadRequest, Code: StatusBadRequestCode, Messages: defaultMessages(messages, "bad request")}
}

func ErrUnauthorized(messages ...string) *ErrorResponse {
	return &ErrorResponse{HttpCode: http.StatusUnauthorized, Code: StatusUnauthorizedCode, Messages: defaultMessages(messages, "unauthorized")}
}

func ErrForbidden(messages ...string) *ErrorResponse {
	return &ErrorResponse{HttpCode: http.StatusForbidden, Code: StatusForbiddenCode, Messages: defaultMessages(messages, "forbidden")}
}

func ErrNotFound(messages ...string) *ErrorResponse {
	return &ErrorResponse{HttpCode: http.StatusNotFound, Code: StatusNotFoundCode, Messages: defaultMessages(messages, "not found")}
}

func ErrMethodNotAllowed(messages ...string) *ErrorResponse {
	return &ErrorResponse{HttpCode: http.StatusMethodNotAllowed, Code: StatusMethodNotAllowedCode, Messages: defaultMessages(messages, "method not allowed")}
}

func ErrRequestTimeout(messages ...string) *ErrorResponse {
	return &ErrorResponse{HttpCode: http.StatusRequestTimeout, Code: StatusRequestTimeoutCode, Messages: defaultMessages(messages, "request timeout")}
}

func ErrConflict(messages ...string) *ErrorResponse {
	return &ErrorResponse{HttpCode: http.StatusConflict, Code: StatusConflictCode, Messages: defaultMessages(messages, "conflict")}
}

func ErrUnprocessable(messages ...string) *ErrorResponse {
	return &ErrorResponse{HttpCode: http.StatusUnprocessableEntity, Code: StatusUnprocessableEntityCode, Messages: defaultMessages(messages, "unprocessable entity")}
}

func ErrTooManyRequests(messages ...string) *ErrorResponse {
	return &ErrorResponse{HttpCode: http.StatusTooManyRequests, Code: StatusTooManyRequestsCode, Messages: defaultMessages(messages, "too many requests")}
}

func ErrRequestEntityTooLarge(messages ...string) *ErrorResponse {
	return &ErrorResponse{HttpCode: http.StatusRequestEntityTooLarge, Code: StatusRequestEntityTooLargeCode, Messages: defaultMessages(messages, "request entity too large")}
}

func ErrUnsupportedMediaType(messages ...string) *ErrorResponse {
	return &ErrorResponse{HttpCode: http.StatusUnsupportedMediaType, Code: StatusUnsupportedMediaTypeCode, Messages: defaultMessages(messages, "unsupported media type")}
}

func ErrInternalServer(messages ...string) *ErrorResponse {
	return &ErrorResponse{HttpCode: http.StatusInternalServerError, Code: StatusInternalServerErrorCode, Messages: defaultMessages(messages, "internal server error")}
}

func ErrBadGateway(messages ...string) *ErrorResponse {
	return &ErrorResponse{HttpCode: http.StatusBadGateway, Code: StatusBadGatewayCode, Messages: defaultMessages(messages, "bad gateway")}
}

func ErrServiceUnavailable(messages ...string) *ErrorResponse {
	return &ErrorResponse{HttpCode: http.StatusServiceUnavailable, Code: StatusServiceUnavailableCode, Messages: defaultMessages(messages, "service unavailable")}
}

func ErrGatewayTimeout(messages ...string) *ErrorResponse {
	return &ErrorResponse{HttpCode: http.StatusGatewayTimeout, Code: StatusGatewayTimeoutCode, Messages: defaultMessages(messages, "gateway timeout")}
}

// FromStatus returns the predefined error of an HTTP status. One without its own
// has the number as its code.
func FromStatus(httpCode int) *ErrorResponse {
	switch httpCode {
	case http.StatusBadRequest:
		return ErrBadRequest()
	case http.StatusUnauthorized:
		return ErrUnauthorized()
	case http.StatusForbidden:
		return ErrForbidden()
	case http.StatusNotFound:
		return ErrNotFound()
	case http.StatusMethodNotAllowed:
		return ErrMethodNotAllowed()
	case http.StatusRequestTimeout:
		return ErrRequestTimeout()
	case http.StatusConflict:
		return ErrConflict()
	case http.StatusRequestEntityTooLarge:
		return ErrRequestEntityTooLarge()
	case http.StatusUnsupportedMediaType:
		return ErrUnsupportedMediaType()
	case http.StatusUnprocessableEntity:
		return ErrUnprocessable()
	case http.StatusTooManyRequests:
		return ErrTooManyRequests()
	case http.StatusInternalServerError:
		return ErrInternalServer()
	case http.StatusBadGateway:
		return ErrBadGateway()
	case http.StatusServiceUnavailable:
		return ErrServiceUnavailable()
	case http.StatusGatewayTimeout:
		return ErrGatewayTimeout()
	default:
		return New(httpCode, strconv.Itoa(httpCode), []string{http.StatusText(httpCode)})
	}
}

func defaultMessages(provided []string, fallback string) []string {
	if len(provided) > 0 {
		return provided
	}
	return []string{fallback}
}
