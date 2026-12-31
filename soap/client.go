// Package soap calls SOAP 1.1 services, with faults, MTOM attachments and errors that
// say whether the operation may have been executed.
package soap

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptrace"

	"github.com/juanMaAV92/go-utils/httpclient"
	"github.com/juanMaAV92/go-utils/logger"
)

const defaultMaxResponseBytes = 64 << 20

// Client makes SOAP 1.1 calls. It never retries.
//
// Call encodes reqBody inside the Body and decodes the response into respBody, which
// can be nil. Its errors are *Fault, *TransportError, *HTTPError or *DecodeError, and
// their text never quotes the response.
type Client interface {
	Call(ctx context.Context, action string, reqBody, respBody any) (*Response, error)
}

// Response has the MTOM attachments by Content-ID, without the < >.
type Response struct {
	Attachments map[string][]byte
}

// Option configures a Client.
type Option func(*client)

// WithMaxResponseBytes limits the response, attachments included. Default: 64 MiB.
func WithMaxResponseBytes(n int64) Option {
	return func(c *client) {
		if n > 0 {
			c.maxResponseBytes = n
		}
	}
}

type client struct {
	http             httpclient.Client
	log              logger.Logger
	endpoint         string
	maxResponseBytes int64
}

// NewClient returns a Client for endpoint. log is optional.
func NewClient(c httpclient.Client, log logger.Logger, endpoint string, opts ...Option) Client {
	out := &client{http: c, log: log, endpoint: endpoint, maxResponseBytes: defaultMaxResponseBytes}
	for _, o := range opts {
		o(out)
	}
	return out
}

func (c *client) Call(ctx context.Context, action string, reqBody, respBody any) (*Response, error) {
	envelope, err := marshalEnvelope(reqBody)
	if err != nil {
		return nil, err
	}
	resp, err := c.call(ctx, action, envelope, respBody)
	if err != nil {
		c.logFailure(ctx, action, err)
		return nil, err
	}
	return resp, nil
}

func (c *client) call(ctx context.Context, action string, envelope []byte, respBody any) (*Response, error) {
	if err := ctx.Err(); err != nil {
		return nil, &TransportError{Err: err}
	}
	var conn connTrace
	resp, err := c.http.Post(httptrace.WithClientTrace(ctx, conn.hooks()), c.endpoint, envelope,
		httpclient.WithHeader("Content-Type", "text/xml; charset=utf-8"),
		httpclient.WithHeader("SOAPAction", `"`+action+`"`),
		httpclient.WithRawResponse(c.maxResponseBytes),
		httpclient.WithRequestBodyLogging(false),
	)
	if _, answered := errors.AsType[*httpclient.StatusError](err); err != nil && !answered {
		return nil, &TransportError{Sent: resp != nil || conn.sent(err), Err: err}
	}

	if resp == nil {
		if err == nil {
			err = errors.New("the client returned neither a response nor an error")
		}
		return nil, &TransportError{Sent: true, Err: err}
	}

	body, attachments, err := splitMultipart(resp.Headers.Get("Content-Type"), resp.Body)
	if err == nil {
		err = unmarshalEnvelope(body, respBody)
	}
	if fault, ok := errors.AsType[*Fault](err); ok {
		return nil, fault
	}
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return nil, &HTTPError{Status: resp.StatusCode}
	}
	if err != nil {
		return nil, &DecodeError{Err: err}
	}
	return &Response{Attachments: attachments}, nil
}

func (c *client) logFailure(ctx context.Context, action string, err error) {
	if c.log == nil {
		return
	}
	if _, ok := errors.AsType[*Fault](err); ok {
		c.log.Warning(ctx, "soap.call", "soap fault", "action", action, "error", err.Error())
		return
	}
	if errors.Is(err, context.Canceled) { // the caller left
		c.log.Warning(ctx, "soap.call", "soap call cancelled", "action", action, "error", err.Error())
		return
	}
	c.log.Error(ctx, "soap.call", "soap call failed", "action", action, "error", err.Error())
}
