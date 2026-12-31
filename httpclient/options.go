package httpclient

import (
	"net/http"
	"net/url"
	"time"
)

const defaultMaxResponseBytes = 64 << 20

type clientConfig struct {
	baseURL          string
	timeout          time.Duration
	retryCount       int
	userAgent        string
	headers          map[string]string
	serviceName      string
	logging          bool
	bodyLogging      bool
	sensitiveKeys    []string
	transport        http.RoundTripper
	jar              http.CookieJar
	maxResponseBytes int64
	raw              bool
}

// ClientOption configures the Client at construction time.
type ClientOption func(*clientConfig)

// WithBaseURL sets the base URL prepended to every request path. A request with an
// absolute URL does not use it.
func WithBaseURL(baseURL string) ClientOption {
	return func(c *clientConfig) { c.baseURL = baseURL }
}

// WithTimeout limits each attempt, reading the body included. Default: 60s; 0 means
// no limit.
func WithTimeout(timeout time.Duration) ClientOption {
	return func(c *clientConfig) { c.timeout = timeout }
}

// WithRetryCount sets how many times to retry a broken connection or a 408, 429,
// 502, 503 or 504. Default: 0. POST and PATCH are not retried, because it could
// repeat the operation, unless the request has WithRetrySafe.
func WithRetryCount(count int) ClientOption {
	return func(c *clientConfig) { c.retryCount = count }
}

// WithUserAgent overrides the default User-Agent header.
func WithUserAgent(userAgent string) ClientOption {
	return func(c *clientConfig) { c.userAgent = userAgent }
}

// WithDefaultHeaders sets headers sent on every request.
func WithDefaultHeaders(headers map[string]string) ClientOption {
	return func(c *clientConfig) { c.headers = headers }
}

// WithServiceName sets the downstream service name used in errors, logs and spans.
func WithServiceName(name string) ClientOption {
	return func(c *clientConfig) { c.serviceName = name }
}

// WithLogging logs a line per request, with credentials hidden and without bodies.
// Can be overridden per-request with WithRequestLogging.
func WithLogging(enable bool) ClientOption {
	return func(c *clientConfig) { c.logging = enable }
}

// WithBodyLogging adds the first 4 KB of both bodies, with credentials hidden, to
// the line of WithLogging. Personal data is not hidden: see WithSensitiveKeys.
func WithBodyLogging(enable bool) ClientOption {
	return func(c *clientConfig) { c.bodyLogging = enable }
}

// WithSensitiveKeys hides more fields, parameters and headers, besides
// redact.DefaultKeys. A redirect to another host drops those headers.
func WithSensitiveKeys(keys ...string) ClientOption {
	return func(c *clientConfig) { c.sensitiveKeys = append(c.sensitiveKeys, keys...) }
}

// WithTransport replaces the connection pool, for a proxy, a client certificate or
// a test.
func WithTransport(rt http.RoundTripper) ClientOption {
	return func(c *clientConfig) { c.transport = rt }
}

// WithCookieJar keeps cookies between requests. Without it none are kept, since a
// client is usually shared by many users.
func WithCookieJar(jar http.CookieJar) ClientOption {
	return func(c *clientConfig) { c.jar = jar }
}

// WithMaxResponseBytes limits the body of a response, once decompressed. A longer
// one is ErrResponseTooLarge. Default: 64 MiB.
func WithMaxResponseBytes(n int64) ClientOption {
	return func(c *clientConfig) {
		if n > 0 {
			c.maxResponseBytes = n
		}
	}
}

// WithRawResponses applies WithRawResponse to every request.
func WithRawResponses() ClientOption {
	return func(c *clientConfig) { c.raw = true }
}

type requestConfig struct {
	headers     http.Header
	query       url.Values
	form        url.Values
	logging     *bool
	bodyLogging *bool
	timeout     *time.Duration
	retrySafe   bool
	raw         bool
	maxBytes    int64
}

func (c *requestConfig) setHeader(key, value string) {
	if c.headers == nil {
		c.headers = make(http.Header)
	}
	c.headers.Set(key, value)
}

func (c *requestConfig) setQuery(key string, values []string) {
	if c.query == nil {
		c.query = make(url.Values)
	}
	c.query[key] = values
}

// RequestOption configures a single HTTP request.
type RequestOption func(*requestConfig)

// WithHeader adds a single header to the request.
func WithHeader(key, value string) RequestOption {
	return func(c *requestConfig) { c.setHeader(key, value) }
}

// WithHeaders merges the given headers into the request.
func WithHeaders(headers map[string]string) RequestOption {
	return func(c *requestConfig) {
		for k, v := range headers {
			c.setHeader(k, v)
		}
	}
}

// WithQueryParam sets a query parameter, repeated once per value. The parameters
// already in the URL stay.
func WithQueryParam(key string, values ...string) RequestOption {
	return func(c *requestConfig) { c.setQuery(key, values) }
}

// WithQueryParams merges the given query parameters into the request.
func WithQueryParams(params map[string]string) RequestOption {
	return func(c *requestConfig) {
		for k, v := range params {
			c.setQuery(k, []string{v})
		}
	}
}

// WithQueryValues merges parameters that may have several values.
func WithQueryValues(values url.Values) RequestOption {
	return func(c *requestConfig) {
		for k, v := range values {
			c.setQuery(k, v)
		}
	}
}

// WithAuthToken sets the Authorization: Bearer header.
func WithAuthToken(token string) RequestOption {
	return WithHeader("Authorization", "Bearer "+token)
}

// WithRequestLogging overrides the client-level logging setting for this request.
func WithRequestLogging(enable bool) RequestOption {
	return func(c *requestConfig) { c.logging = &enable }
}

// WithRequestBodyLogging overrides WithBodyLogging for both bodies of this request.
func WithRequestBodyLogging(enable bool) RequestOption {
	return func(c *requestConfig) { c.bodyLogging = &enable }
}

// WithRequestTimeout replaces the timeout of the client, longer or shorter. It
// limits each attempt; to limit them all, use the context.
func WithRequestTimeout(d time.Duration) RequestOption {
	return func(c *requestConfig) { c.timeout = &d }
}

// WithRetrySafe allows WithRetryCount to retry a POST or a PATCH. Use it only if
// the other service ignores a repeated request.
func WithRetrySafe() RequestOption {
	return func(c *requestConfig) { c.retrySafe = true }
}

// WithRawResponse returns the body exactly as the server sent it, never
// decompressed, and never logs it. maxBytes limits it; 0 keeps the limit of the
// client.
func WithRawResponse(maxBytes int64) RequestOption {
	return func(c *requestConfig) { c.raw, c.maxBytes = true, maxBytes }
}

// WithFormData sets form-encoded body data.
// Automatically sets Content-Type to application/x-www-form-urlencoded.
func WithFormData(data map[string]string) RequestOption {
	return func(c *requestConfig) {
		if c.form == nil {
			c.form = make(url.Values)
		}
		for k, v := range data {
			c.form.Set(k, v)
		}
	}
}
