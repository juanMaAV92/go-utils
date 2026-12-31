package httpclient

import (
	"context"
	stderrors "errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/juanMaAV92/go-utils/errors"
)

func answering(status int, body string) Client {
	return New(nil, WithServiceName("payments"), WithTransport(transport(func(*http.Request) (*http.Response, error) {
		return reply(status, body), nil
	})))
}

func TestCall(t *testing.T) {
	type item struct {
		ID   string `json:"id"`
		Size int    `json:"size"`
	}
	got, err := Call[item](t.Context(), answering(200, `{"id":"a","size":2}`), "GET", "http://h/", nil)
	if err != nil || got != (item{"a", 2}) {
		t.Errorf("got %+v, %v", got, err)
	}
	if p, err := Call[*item](t.Context(), answering(204, ""), "DELETE", "http://h/", nil); err != nil || p != nil {
		t.Errorf("204: got %+v, %v", p, err)
	}
	for name, body := range map[string]string{
		"html":       "<html>10203040</html>",
		"wrong type": `{"id":"a","size":"10203040"}`,
		"number":     `{"id":10203040}`,
		"cut":        `{"id":"10203040`,
	} {
		got, err := Call[item](t.Context(), answering(200, body), "GET", "http://h/", nil)
		if err == nil || !strings.Contains(err.Error(), "payments") || strings.Contains(err.Error(), "10203040") {
			t.Errorf("%s: got %v", name, err)
		}
		if got != (item{}) {
			t.Errorf("%s: half a value: %+v", name, got)
		}
	}
	if _, err := Call[item](t.Context(), answering(200, `{"id":10203040}`), "GET", "http://h/", nil); !strings.Contains(fmt.Sprint(err), "id") {
		t.Errorf("the error must name the field: %v", err)
	}
	if _, err := Call[item](t.Context(), answering(404, "{}"), "GET", "http://h/", nil); !isStatus(err, 404) {
		t.Errorf("got %v", err)
	}
}

func isStatus(err error, code int) bool {
	se, ok := stderrors.AsType[*StatusError](err)
	return ok && se.StatusCode == code
}

func TestToErrorResponse(t *testing.T) {
	status := func(code int, body string) error {
		return &StatusError{Service: "payments", StatusCode: code, Body: []byte(body)}
	}
	network := &requestError{text: "httpclient: GET payments: EOF", err: io.EOF}
	for name, tc := range map[string]struct {
		err      error
		statuses []int
		want     *errors.ErrorResponse
	}{
		"same code":           {status(409, `{"code":"ALREADY_PAID","messages":["ya se pagó"]}`), nil, errors.New(409, "ALREADY_PAID", []string{"ya se pagó"})},
		"wrapped":             {fmt.Errorf("pay: %w", status(422, `{"code":"X"}`)), nil, errors.New(422, "X", nil)},
		"400":                 {status(400, ""), nil, errors.ErrBadRequest()},
		"404 with html":       {status(404, "<html>"), nil, errors.ErrNotFound()},
		"409 of another kind": {status(409, `{"error":"x"}`), nil, errors.ErrConflict()},
		"422 without body":    {status(422, ""), nil, errors.ErrUnprocessable()},
		"401":                 {status(401, `{"code":"BAD_KEY"}`), nil, errors.ErrBadGateway()},
		"403":                 {status(403, ""), nil, errors.ErrBadGateway()},
		"500":                 {status(500, `{"code":"X"}`), nil, errors.ErrBadGateway()},
		"network":             {network, nil, errors.ErrBadGateway()},
		"timeout":             {&requestError{text: "x", err: context.DeadlineExceeded}, nil, errors.ErrGatewayTimeout()},
		"slow connection":     {&requestError{text: "x", err: &net.OpError{Op: "dial", Err: os.ErrDeadlineExceeded}}, nil, errors.ErrGatewayTimeout()},
		"403 on request":      {status(403, ""), []int{403}, errors.ErrForbidden()},
		"404 not on the list": {status(404, ""), []int{403}, errors.ErrBadGateway()},
		"unknown on request":  {status(418, ""), []int{418}, errors.New(418, "418", []string{"I'm a teapot"})},
	} {
		t.Run(name, func(t *testing.T) {
			got, ok := ToErrorResponse(tc.err, tc.statuses...).(*errors.ErrorResponse)
			if !ok || got.HttpCode != tc.want.HttpCode || got.Code != tc.want.Code || !reflect.DeepEqual(got.Messages, tc.want.Messages) {
				t.Fatalf("got %v", got)
			}
			if !stderrors.Is(got, tc.err) {
				t.Error("the cause is lost")
			}
		})
	}
	if err := ToErrorResponse(nil); err != nil {
		t.Errorf("got %v", err)
	}
	canceled := &requestError{err: context.Canceled}
	if err := ToErrorResponse(canceled); err != error(canceled) {
		t.Errorf("got %v", err)
	}
	own := errors.ErrConflict("ours")
	if err := ToErrorResponse(own); err != error(own) {
		t.Errorf("an error of ours must stay: %v", err)
	}
}

// silent is a badly configured test double: no response and no error.
type silent struct{ Client }

func (silent) Do(context.Context, string, string, any, ...RequestOption) (*Response, error) {
	return nil, nil
}

func TestCall_NilResponse(t *testing.T) {
	if _, err := Call[string](t.Context(), silent{}, "GET", "/", nil); err == nil {
		t.Error("want an error")
	}
}

func TestToErrorResponse_RealTimeout(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer srv.Close()
	defer close(release)
	_, err := New(nil, WithTimeout(20*time.Millisecond)).Get(t.Context(), srv.URL)
	if resp, ok := ToErrorResponse(err).(*errors.ErrorResponse); !ok || resp.HttpCode != http.StatusGatewayTimeout {
		t.Errorf("got %v", err)
	}
}

// The details of another service are not ours to publish.
func TestToErrorResponse_Details(t *testing.T) {
	err := ToErrorResponse(&StatusError{StatusCode: 409, Body: []byte(`{"code":"C","messages":["m"],"details":{"current_version":3},"extra":1}`)})
	resp, ok := err.(*errors.ErrorResponse)
	if !ok || resp.Code != "C" || resp.Messages[0] != "m" || resp.Details != nil {
		t.Errorf("got %+v", err)
	}
}
