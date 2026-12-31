// Package httpclient makes requests to other services, with timeouts, safe retries,
// traces and logs that never have credentials.
package httpclient

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/juanMaAV92/go-utils/logger"
	"github.com/juanMaAV92/go-utils/redact"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/trace"
)

// Client is the interface for making outbound HTTP requests.
//
// The body can be nil, a string, []byte, an io.Reader, which is sent without
// loading it in memory and never retried, or any other value, sent as JSON,
// or as XML if the Content-Type says so.
//
// A response that is not 2xx returns both the Response and a *StatusError. Any other
// failure returns the cause without the URL; the Response is nil, or has only the
// status and headers if the body could not be read.
type Client interface {
	Do(ctx context.Context, method, url string, body any, opts ...RequestOption) (*Response, error)
	Get(ctx context.Context, url string, opts ...RequestOption) (*Response, error)
	Post(ctx context.Context, url string, body any, opts ...RequestOption) (*Response, error)
	Put(ctx context.Context, url string, body any, opts ...RequestOption) (*Response, error)
	Delete(ctx context.Context, url string, body any, opts ...RequestOption) (*Response, error)
	Patch(ctx context.Context, url string, body any, opts ...RequestOption) (*Response, error)
}

// Response holds the result of an HTTP request.
type Response struct {
	StatusCode int
	Body       []byte
	Headers    http.Header
	Success    bool // 2xx
}

// JSON decodes the response body into dest.
func (r *Response) JSON(dest any) error {
	return json.Unmarshal(r.Body, dest)
}

// String returns the response body as a string.
func (r *Response) String() string {
	return string(r.Body)
}

type client struct {
	http     *http.Client
	log      logger.Logger
	tracer   trace.Tracer
	redactor *redact.Redactor
	config   clientConfig
}

// New creates a new Client. logger is optional — pass nil to disable request logging.
// Create one per service and share it: each has its own connections.
func New(log logger.Logger, opts ...ClientOption) Client {
	cfg := clientConfig{
		timeout:          60 * time.Second,
		userAgent:        "go-http-client/1.0",
		serviceName:      "upstream",
		maxResponseBytes: defaultMaxResponseBytes,
	}
	for _, o := range opts {
		o(&cfg)
	}
	if cfg.transport == nil {
		cfg.transport = newTransport()
	}
	c := &client{
		log:      log,
		tracer:   otel.Tracer("github.com/juanMaAV92/go-utils/httpclient"),
		redactor: redact.New(cfg.sensitiveKeys...),
		config:   cfg,
	}
	c.http = &http.Client{Transport: cfg.transport, Jar: cfg.jar, CheckRedirect: c.checkRedirect}
	return c
}

func newTransport() http.RoundTripper {
	base, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return http.DefaultTransport // the program replaced it
	}
	t := base.Clone()
	t.MaxIdleConnsPerHost = 100 // the default, 2, reconnects all the time under load
	return t
}

func (c *client) Get(ctx context.Context, url string, opts ...RequestOption) (*Response, error) {
	return c.Do(ctx, http.MethodGet, url, nil, opts...)
}

func (c *client) Post(ctx context.Context, url string, body any, opts ...RequestOption) (*Response, error) {
	return c.Do(ctx, http.MethodPost, url, body, opts...)
}

func (c *client) Put(ctx context.Context, url string, body any, opts ...RequestOption) (*Response, error) {
	return c.Do(ctx, http.MethodPut, url, body, opts...)
}

func (c *client) Delete(ctx context.Context, url string, body any, opts ...RequestOption) (*Response, error) {
	return c.Do(ctx, http.MethodDelete, url, body, opts...)
}

func (c *client) Patch(ctx context.Context, url string, body any, opts ...RequestOption) (*Response, error) {
	return c.Do(ctx, http.MethodPatch, url, body, opts...)
}
