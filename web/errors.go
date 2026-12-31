package web

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/juanMaAV92/go-utils/errors"
	"github.com/juanMaAV92/go-utils/logger"
	"github.com/juanMaAV92/go-utils/redact"
	"go.opentelemetry.io/otel/trace"
)

// statusClientGone is what the access log shows when the client left before the
// answer. Nobody receives it.
const statusClientGone = 499

var redactor = redact.New()

// describesBody has the headers that a handler sets for its own body. They are wrong
// once an error replaces it.
var describesBody = []string{
	"Content-Length", "Content-Encoding", "Content-Disposition", "Content-Language",
	"Content-Range", "Accept-Ranges", "Etag", "Last-Modified",
}

// ToErrorResponse returns the *errors.ErrorResponse in the chain of err. Any other
// error becomes a 500 with err as its cause.
func ToErrorResponse(err error) *errors.ErrorResponse {
	var resp *errors.ErrorResponse
	if stderrors.As(err, &resp) && resp != nil && resp.HttpCode >= 400 && resp.HttpCode <= 599 {
		return resp
	}
	var tooLarge *http.MaxBytesError
	if stderrors.As(err, &tooLarge) {
		return errors.ErrRequestEntityTooLarge().WithCause(err)
	}
	return errors.ErrInternalServer().WithCause(err)
}

// WriteError answers with err as JSON and logs the cause if it is a 5xx. If the
// response has already started it only logs, whatever the status: nobody else will
// know about err. A nil err does nothing.
func WriteError(w http.ResponseWriter, r *http.Request, log logger.Logger, err error) {
	if err != nil {
		writeError(w, r, log, err)
	}
}

func writeError(w http.ResponseWriter, r *http.Request, log logger.Logger, err error, extra ...any) {
	resp := ToErrorResponse(err)
	s := stateOf(r.Context())
	started := s != nil && s.w.status != 0
	if resp.HttpCode >= 500 || started {
		gone := stderrors.Is(r.Context().Err(), context.Canceled)
		logFailure(r, s, log, resp.HttpCode, err, gone, extra)
		if gone && s != nil {
			s.status = statusClientGone
		}
	}
	if started {
		return
	}
	body, encodeErr := json.Marshal(resp)
	if encodeErr != nil {
		body = []byte(`{"code":"` + errors.StatusInternalServerErrorCode + `"}`)
	}
	h := w.Header()
	for _, name := range describesBody {
		h.Del(name)
	}
	h.Set("Content-Type", "application/json")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(resp.HttpCode)
	_, _ = w.Write(body)
}

// overloaded says if status means too much load, or a failure of another service: this
// one works as it should.
func overloaded(status int) bool {
	return status == http.StatusServiceUnavailable || status == http.StatusGatewayTimeout
}

func logFailure(r *http.Request, s *state, log logger.Logger, status int, err error, gone bool, extra []any) {
	text := redactor.Error(err)
	if text == "" {
		text = fmt.Sprintf("the handler returned a nil %T as an error", err)
	}
	args := []any{"error", text, "status", status, "method", r.Method, "path", redactor.URL(r.URL.Path)}
	if s != nil {
		args = append(args, "route", s.path())
		if s.requestID != "" {
			args = append(args, "request_id", s.requestID)
		}
	}
	args = append(args, extra...)
	trace.SpanFromContext(r.Context()).RecordError(stderrors.New(text))
	const step = "web.error"
	switch {
	case log == nil:
		slog.Default().ErrorContext(r.Context(), "request failed", args...)
	case gone:
		log.Warning(r.Context(), step, "the client left before the answer", args...)
	case overloaded(status):
		log.Warning(r.Context(), step, "request failed", args...)
	default:
		log.Error(r.Context(), step, "request failed", args...)
	}
}
