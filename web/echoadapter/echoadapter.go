// Package echoadapter connects Echo with this library. It is the only package that
// imports Echo, together with echotest.
package echoadapter

import (
	stderrors "errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/juanMaAV92/go-utils/errors"
	"github.com/juanMaAV92/go-utils/logger"
	"github.com/juanMaAV92/go-utils/web"
	"github.com/labstack/echo/v4"
)

// HTTPErrorHandler answers every error with the JSON of errors.ErrorResponse and logs
// the cause of a 5xx, as web.WriteError does.
//
//	e.HTTPErrorHandler = echoadapter.HTTPErrorHandler(log)
func HTTPErrorHandler(log logger.Logger) echo.HTTPErrorHandler {
	return func(err error, c echo.Context) {
		var own *errors.ErrorResponse
		var fromEcho *echo.HTTPError
		if !stderrors.As(err, &own) && stderrors.As(err, &fromEcho) {
			resp := errors.FromStatus(fromEcho.Code)
			if resp.Code == strconv.Itoa(fromEcho.Code) { // it has no predefined error
				resp = resp.WithMessage(fmt.Sprint(fromEcho.Message))
			}
			err = resp.WithCause(err)
		}
		var w http.ResponseWriter = c.Response()
		if c.Response().Committed {
			w = discard{}
			err = errors.ErrInternalServer().WithCause(err) // so that a 4xx is logged too
		}
		web.WriteError(w, c.Request(), log, err)
	}
}

// discard stands in for a response that has already started: the failure is only
// logged.
type discard struct{}

func (discard) Header() http.Header         { return http.Header{} }
func (discard) Write(b []byte) (int, error) { return len(b), nil }
func (discard) WriteHeader(int)             {}
