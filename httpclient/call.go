package httpclient

import (
	"bytes"
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"net"
	"net/http"
	"slices"

	"github.com/juanMaAV92/go-utils/errors"
)

// Call makes a request and decodes the JSON of the response into a T. An empty
// response gives the zero value. Its errors never quote the body.
//
//	user, err := httpclient.Call[User](ctx, client, http.MethodGet, "/users/1", nil)
func Call[T any](ctx context.Context, c Client, method, url string, body any, opts ...RequestOption) (T, error) {
	var out, zero T
	resp, err := c.Do(ctx, method, url, body, opts...)
	if err == nil && resp == nil {
		return zero, stderrors.New("httpclient: the client returned neither a response nor an error")
	}
	if err != nil || len(bytes.TrimSpace(resp.Body)) == 0 {
		return zero, err
	}
	if err := json.Unmarshal(resp.Body, &out); err != nil {
		service := "upstream"
		if own, ok := c.(*client); ok {
			service = own.config.serviceName
		}
		reason := "it is not valid JSON"
		if wrong, ok := stderrors.AsType[*json.UnmarshalTypeError](err); ok {
			reason = fmt.Sprintf("field %q does not fit in %s", wrong.Field, wrong.Type)
		}
		return zero, &requestError{text: "httpclient: decode the response of " + method + " " + service + ": " + reason, err: err}
	}
	return out, nil
}

// ToErrorResponse turns an error of a Client into the answer for our own caller,
// with err as its cause.
//
// A response with one of the given statuses, by default 400, 404, 409 and 422, keeps
// its status, and also its code and messages if the body has the shape of
// errors.ErrorResponse. Anything else is a 502, even a 401 or a 403: they are about
// the credentials of this service, not those of the user. If the other service did not
// answer in time, it is a 504.
//
// A cancellation and an *errors.ErrorResponse stay the same.
func ToErrorResponse(err error, statuses ...int) error {
	var own *errors.ErrorResponse
	if err == nil || stderrors.Is(err, context.Canceled) || stderrors.As(err, &own) {
		return err
	}
	if len(statuses) == 0 {
		statuses = []int{http.StatusBadRequest, http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity}
	}
	var status *StatusError
	if !stderrors.As(err, &status) || !slices.Contains(statuses, status.StatusCode) {
		if late, ok := stderrors.AsType[net.Error](err); ok && late.Timeout() {
			return errors.ErrGatewayTimeout().WithCause(err)
		}
		return errors.ErrBadGateway().WithCause(err)
	}
	var theirs errors.ErrorResponse
	if json.Unmarshal(status.Body, &theirs) == nil && theirs.Code != "" {
		return errors.New(status.StatusCode, theirs.Code, theirs.Messages).WithDetails(theirs.Details).WithCause(err)
	}
	return errors.FromStatus(status.StatusCode).WithCause(err)
}
