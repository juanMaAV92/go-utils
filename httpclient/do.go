package httpclient

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/juanMaAV92/go-utils/logger"
	"github.com/juanMaAV92/go-utils/retry"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	semconv "go.opentelemetry.io/otel/semconv/v1.34.0"
	"go.opentelemetry.io/otel/trace"
)

const maxLoggedBody = 4 << 10

// call is one request, ready to be sent once per attempt.
type call struct {
	method   string
	url      *url.URL
	shownURL string // without credentials
	header   http.Header
	body     []byte
	stream   io.Reader // instead of body
	timeout  time.Duration
	raw      bool
	maxBytes int64
	attempts int
}

func (c *client) Do(ctx context.Context, method, url string, body any, opts ...RequestOption) (*Response, error) {
	if ctx == nil {
		return nil, errors.New("httpclient: the context is nil")
	}
	var cfg requestConfig
	for _, o := range opts {
		o(&cfg)
	}
	start := time.Now()
	req := &call{method: method}
	err := c.prepare(req, url, body, &cfg)
	var resp *Response
	if err == nil {
		resp, err = c.send(ctx, req, cfg.retrySafe)
	} else if closer, ok := body.(io.Closer); ok {
		_ = closer.Close() // as net/http does with a request that fails
	}
	c.logCall(ctx, req, &cfg, resp, err, time.Since(start))
	return resp, err
}

// prepare resolves the URL, the headers and the body.
func (c *client) prepare(req *call, rawURL string, body any, cfg *requestConfig) error {
	req.timeout = c.config.timeout
	if cfg.timeout != nil {
		req.timeout = *cfg.timeout
	}
	req.raw = c.config.raw || cfg.raw
	req.maxBytes = c.config.maxResponseBytes
	if cfg.maxBytes > 0 {
		req.maxBytes = cfg.maxBytes
	}

	u, err := c.resolve(rawURL)
	if err != nil {
		// The cause of a bad URL quotes parts of it, such as the password.
		return c.fail(req.method, errors.New("the URL is not valid"))
	}
	if len(cfg.query) > 0 {
		if u.RawQuery != "" {
			u.RawQuery += "&"
		}
		u.RawQuery += cfg.query.Encode()
	}
	req.url, req.shownURL = u, c.redactor.URL(u.String())

	req.header = make(http.Header, len(c.config.headers)+len(cfg.headers)+4)
	if c.config.userAgent != "" {
		req.header.Set("User-Agent", c.config.userAgent)
	}
	for k, v := range c.config.headers {
		req.header.Set(k, v)
	}
	for k, v := range cfg.headers {
		req.header[k] = v
	}
	if req.raw && req.header.Get("Accept-Encoding") == "" {
		// Without this net/http asks for gzip and decompresses it.
		req.header.Set("Accept-Encoding", "identity")
	}

	switch b := body.(type) {
	case nil:
	case string:
		req.body = []byte(b)
	case []byte:
		req.body = b
	case io.Reader:
		req.stream = b
	default:
		encode := json.Marshal
		if strings.Contains(req.header.Get("Content-Type"), "xml") {
			encode = xml.Marshal
		}
		if req.body, err = encode(b); err != nil {
			return c.fail(req.method, fmt.Errorf("encode the body: %w", err))
		}
	}
	if len(cfg.form) > 0 {
		req.body, req.stream = []byte(cfg.form.Encode()), nil
		req.header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else if body != nil && req.header.Get("Content-Type") == "" {
		req.header.Set("Content-Type", "application/json")
	}
	if ct := req.header.Get("Content-Type"); req.header.Get("Accept") == "" && (strings.Contains(ct, "json") || strings.Contains(ct, "xml")) {
		req.header.Set("Accept", ct)
	}
	return nil
}

// resolve joins raw to the base URL, unless raw is absolute.
func (c *client) resolve(raw string) (*url.URL, error) {
	if u, err := url.Parse(raw); c.config.baseURL == "" || err == nil && u.Scheme != "" && u.Host != "" {
		return u, err
	}
	base := strings.TrimRight(c.config.baseURL, "/")
	if raw != "" && !strings.ContainsRune("/?#", rune(raw[0])) {
		base += "/"
	}
	return url.Parse(base + raw)
}

// send makes the attempts and returns the last response, also when it fails.
func (c *client) send(ctx context.Context, req *call, retrySafe bool) (*Response, error) {
	policy := retry.Policy{Attempts: 1, Retryable: retryable}
	if req.stream == nil && (retrySafe || idempotent(req.method)) {
		policy.Attempts += max(0, c.config.retryCount)
	}
	var last *Response
	_, err := retry.Do(ctx, policy, func(ctx context.Context) (struct{}, error) {
		req.attempts++
		var err error
		last, err = c.attempt(ctx, req)
		return struct{}{}, err
	})
	if req.attempts == 0 { // the context had already ended
		err = c.fail(req.method, err)
	}
	return last, err
}

func idempotent(method string) bool {
	switch method {
	case http.MethodPost, http.MethodPatch, http.MethodConnect:
		return false
	default:
		return true
	}
}

func retryable(err error) bool {
	if errors.Is(err, context.Canceled) || errors.Is(err, ErrResponseTooLarge) {
		return false
	}
	_, network := errors.AsType[*net.OpError](err)
	return network || errors.Is(err, io.EOF) || retry.IsTransient(err)
}

func (c *client) attempt(parent context.Context, req *call) (*Response, error) {
	ctx, span := c.tracer.Start(parent, "HTTP "+req.method, trace.WithSpanKind(trace.SpanKindClient), trace.WithAttributes(
		semconv.HTTPRequestMethodKey.String(req.method),
		semconv.URLFull(req.shownURL),
		semconv.ServerAddress(req.url.Hostname()),
		semconv.PeerService(c.config.serviceName),
	))
	defer span.End()
	if port, err := strconv.Atoi(req.url.Port()); err == nil {
		span.SetAttributes(semconv.ServerPort(port))
	}
	if req.attempts > 1 {
		span.SetAttributes(semconv.HTTPRequestResendCount(req.attempts - 1))
	}
	if req.timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, req.timeout)
		defer cancel()
	}

	resp, err := c.roundTrip(ctx, req)
	if resp != nil {
		span.SetAttributes(semconv.HTTPResponseStatusCode(resp.StatusCode))
	}
	if err != nil {
		if ended := parent.Err(); ended != nil && !errors.Is(err, ended) {
			err = errors.Join(ended, err) // net/http returns the cause of the cancellation
		}
		err = c.fail(req.method, err)
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return resp, err
	}
	if !resp.Success {
		span.SetStatus(codes.Error, http.StatusText(resp.StatusCode))
		return resp, &StatusError{Service: c.config.serviceName, Method: req.method, StatusCode: resp.StatusCode, Header: resp.Headers, Body: resp.Body}
	}
	return resp, nil
}

func (c *client) roundTrip(ctx context.Context, req *call) (*Response, error) {
	body := req.stream
	if body == nil && req.body != nil {
		body = bytes.NewReader(req.body)
	}
	r, err := http.NewRequestWithContext(ctx, req.method, "", body)
	if err != nil {
		return nil, err
	}
	r.URL, r.Host, r.Header = req.url, req.header.Get("Host"), req.header.Clone()
	otel.GetTextMapPropagator().Inject(ctx, carrier{r.Header, req.header})

	res, err := c.http.Do(r)
	if err != nil {
		if withURL, ok := errors.AsType[*url.Error](err); ok {
			err = withURL.Err
		}
		return nil, err
	}
	defer func() { _ = res.Body.Close() }()
	resp := &Response{StatusCode: res.StatusCode, Headers: res.Header}
	if resp.Body, err = readBody(res, req); err != nil {
		return resp, err
	}
	resp.Success = res.StatusCode >= 200 && res.StatusCode < 300
	return resp, nil
}

func readBody(res *http.Response, req *call) ([]byte, error) {
	if req.method == http.MethodHead {
		return nil, nil // Content-Length is the size that a GET would have
	}
	size, src := res.ContentLength, io.Reader(res.Body)
	if !req.raw && size != 0 && strings.EqualFold(res.Header.Get("Content-Encoding"), "gzip") {
		// The caller asked for gzip: net/http only decompresses what it asked for.
		zr, err := gzip.NewReader(src)
		if errors.Is(err, io.EOF) {
			return nil, nil
		} else if err != nil {
			return nil, err
		}
		size, src = -1, zr
		res.Header.Del("Content-Encoding")
		res.Header.Del("Content-Length")
	}
	if size > req.maxBytes {
		return nil, ErrResponseTooLarge
	}
	var buf bytes.Buffer
	if size > 0 {
		buf.Grow(int(min(size, 1<<20)) + bytes.MinRead)
	}
	n, err := buf.ReadFrom(io.LimitReader(src, min(req.maxBytes, math.MaxInt64-1)+1))
	if err != nil {
		return nil, err
	}
	if n > req.maxBytes {
		return nil, ErrResponseTooLarge
	}
	return buf.Bytes(), nil
}

// fail names the service and hides the credentials that err may quote.
func (c *client) fail(method string, err error) error {
	return &requestError{text: "httpclient: " + method + " " + c.config.serviceName + ": " + c.redactor.Error(err), err: err}
}

// travels has the headers that another host may see. Any other one could be a
// credential with a name that nobody told us.
var travels = map[string]bool{
	"Accept": true, "Accept-Encoding": true, "Accept-Language": true, "Content-Type": true, "User-Agent": true,
	"Range": true, "If-Match": true, "If-None-Match": true, "If-Modified-Since": true, "If-Unmodified-Since": true, "If-Range": true,
	"Traceparent": true, "Tracestate": true,
}

// checkRedirect drops the headers when the request leaves its host. net/http only
// drops Authorization and Cookie, and puts the last URL in Referer.
func (c *client) checkRedirect(r *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("stopped after 10 redirects")
	}
	first, last := via[0].URL, via[len(via)-1].URL
	left := r.URL.Host != last.Host
	for _, hop := range via[1:] {
		left = left || hop.URL.Host != first.Host
	}
	if left || first.Scheme == "https" && r.URL.Scheme != "https" {
		for name := range r.Header {
			if !travels[name] {
				delete(r.Header, name)
			}
		}
	}
	return nil
}

func (c *client) logCall(ctx context.Context, req *call, cfg *requestConfig, resp *Response, err error, took time.Duration) {
	enabled, bodies := c.config.logging, c.config.bodyLogging
	if cfg.logging != nil {
		enabled = *cfg.logging
	}
	if cfg.bodyLogging != nil {
		bodies = *cfg.bodyLogging
	}
	if !enabled || c.log == nil {
		return
	}
	status := 0
	if resp != nil {
		status = resp.StatusCode
	}
	fields := []any{
		"method", req.method,
		"url", req.shownURL,
		"downstream_service", c.config.serviceName,
		"status_code", status,
		"response_time", took.String(),
		"success", err == nil,
		"attempts", req.attempts,
	}
	if bodies && len(req.body) > 0 {
		fields = append(fields, "request_body", c.shownBody(req.body))
	}
	if bodies && !req.raw && resp != nil && len(resp.Body) > 0 {
		fields = append(fields, "response_body", c.shownBody(resp.Body))
	}
	if err == nil {
		c.log.Info(ctx, "httpclient.request", "request completed", fields...)
		return
	}
	write := logger.Logger.Error
	_, answered := errors.AsType[*StatusError](err)
	if answered || errors.Is(ctx.Err(), context.Canceled) {
		write = logger.Logger.Warning
	}
	write(c.log, ctx, "httpclient.request", "request failed", append(fields, "error", err.Error())...)
}

// shownBody hides the credentials before it cuts: a broken JSON cannot be read.
func (c *client) shownBody(b []byte) string {
	s := c.redactor.Body(b)
	if len(s) <= maxLoggedBody {
		return s
	}
	end := maxLoggedBody
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end] + "…"
}

// carrier writes the trace headers unless the caller set them.
type carrier struct{ header, own http.Header }

var _ propagation.TextMapCarrier = carrier{}

func (c carrier) Get(key string) string { return c.header.Get(key) }
func (c carrier) Keys() []string        { return propagation.HeaderCarrier(c.header).Keys() }
func (c carrier) Set(key, value string) {
	if c.own.Get(key) == "" {
		c.header.Set(key, value)
	}
}
