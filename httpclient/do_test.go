package httpclient

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/juanMaAV92/go-utils/internal/logtest"
	"github.com/juanMaAV92/go-utils/logger"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func reply(status int, body string, header ...string) *http.Response {
	h := http.Header{}
	for i := 0; i+1 < len(header); i += 2 {
		h.Add(header[i], header[i+1])
	}
	return &http.Response{StatusCode: status, Header: h, ContentLength: -1, Body: io.NopCloser(strings.NewReader(body))}
}

func recordSpans(t *testing.T) *tracetest.SpanRecorder {
	t.Helper()
	rec := tracetest.NewSpanRecorder()
	provider, propagator := otel.GetTracerProvider(), otel.GetTextMapPropagator()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() { otel.SetTracerProvider(provider); otel.SetTextMapPropagator(propagator) })
	return rec
}

func spanText(rec *tracetest.SpanRecorder) string {
	var b strings.Builder
	for _, s := range rec.Ended() {
		fmt.Fprintf(&b, "%s %+v %+v %+v\n", s.Name(), s.Attributes(), s.Events(), s.Status())
	}
	return b.String()
}

func TestDo_ErrorHidesURL(t *testing.T) {
	spans, log := recordSpans(t), &logtest.Recorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			w.Header()["Location"] = []string{"http://h/%zz?token=abc"}
			w.WriteHeader(http.StatusFound)
			return
		}
		panic(http.ErrAbortHandler)
	}))
	defer srv.Close()
	c := New(log, WithLogging(true), WithServiceName("payments"))

	_, err := c.Get(t.Context(), srv.URL+"/p?token=abc")
	if !errors.Is(err, io.EOF) || err.Error() != "httpclient: GET payments: EOF" {
		t.Errorf("got %v", err)
	}
	_, refused := c.Get(t.Context(), "http://127.0.0.1:1/p?token=abc")
	if _, ok := errors.AsType[interface {
		error
		Timeout() bool
	}](refused); !ok {
		t.Errorf("the network error is lost: %v", refused)
	}
	_, redirect := c.Get(t.Context(), srv.URL+"/redirect")
	_, invalid := c.Get(t.Context(), "http://user:abc/d@h/")

	all := log.Text() + spanText(spans)
	for _, err := range []error{err, refused, redirect, invalid} {
		if err == nil {
			t.Fatal("expected an error")
		}
		all += err.Error()
	}
	if strings.Contains(all, "abc") {
		t.Errorf("the secret leaked: %s", all)
	}
	if len(log.Entries(logger.ErrorLevel)) != 4 {
		t.Errorf("each failure needs its line: %s", log.Text())
	}
}

func TestDo_RedirectDropsSecrets(t *testing.T) {
	var got http.Header
	final := func(w http.ResponseWriter, r *http.Request) { got = r.Header }
	var back string // where the other host returns to
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/back" {
			http.Redirect(w, r, back, http.StatusFound)
			return
		}
		final(w, r)
	}))
	defer other.Close()
	mux := http.NewServeMux()
	first := httptest.NewServer(mux)
	defer first.Close()
	mux.HandleFunc("/same", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/final", http.StatusFound) })
	mux.HandleFunc("/other", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, other.URL, http.StatusFound) })
	mux.HandleFunc("/loop", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/loop", http.StatusFound) })
	mux.HandleFunc("/back", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, other.URL+"/back", http.StatusFound) })
	mux.HandleFunc("/final", final)
	back = first.URL + "/same"

	c := New(nil, WithBaseURL(first.URL), WithDefaultHeaders(map[string]string{"X-Api-Key": "k"}), WithSensitiveKeys("X-Signed-By"))
	// Most of these are not in redact.DefaultKeys: nobody can know every name.
	secrets := []string{"X-Api-Key", "Authorization", "X-Auth-Token", "X-Signed-By", "X-Internal-Key", "X-User-Email", "Baggage"}
	call := func(path string) {
		t.Helper()
		got = nil
		if _, err := c.Get(t.Context(), path+"?token=abc", WithAuthToken("t"), WithHeaders(map[string]string{"X-Auth-Token": "t", "X-Signed-By": "s", "X-Internal-Key": "k", "X-User-Email": "a@x.com", "Baggage": "b", "Accept": "text/csv", "Range": "bytes=0-9"})); err != nil {
			t.Fatal(err)
		}
		if got.Get("Accept") != "text/csv" || got.Get("Range") != "bytes=0-9" || got.Get("User-Agent") == "" {
			t.Errorf("%s: got %v", path, got)
		}
	}
	call("/same")
	for _, name := range secrets {
		if got.Get(name) == "" {
			t.Errorf("same host: %s is lost", name)
		}
	}
	for _, path := range []string{"/other", "/back"} {
		call(path)
		for _, name := range append(secrets, "Referer") {
			if got.Get(name) != "" {
				t.Errorf("%s: %s = %q", path, name, got.Get(name))
			}
		}
	}
	if _, err := c.Get(t.Context(), "/loop"); err == nil || !strings.Contains(err.Error(), "10 redirects") {
		t.Errorf("got %v", err)
	}
}

func TestDo_StatusError(t *testing.T) {
	log := &logtest.Recorder{}
	c := New(log, WithLogging(true), WithServiceName("payments"), WithTransport(transport(func(*http.Request) (*http.Response, error) {
		return reply(409, `{"password":"abc"}`, "X-Id", "1"), nil
	})))
	resp, err := c.Post(t.Context(), "http://h/", nil)
	se, ok := errors.AsType[*StatusError](err)
	if !ok || se.StatusCode != 409 || se.Service != "payments" || se.Method != "POST" || string(se.Body) != `{"password":"abc"}` || se.Header.Get("X-Id") != "1" {
		t.Fatalf("got %#v", err)
	}
	if err.Error() != "httpclient: POST payments returned 409" {
		t.Errorf("got %q", err.Error())
	}
	if resp == nil || resp.StatusCode != 409 || resp.Success || resp.String() != `{"password":"abc"}` {
		t.Errorf("got %+v", resp)
	}
	if len(log.Entries(logger.WarningLevel)) != 1 || strings.Contains(log.Text(), "abc") {
		t.Errorf("got %s", log.Text())
	}
}

func TestDo_Retry(t *testing.T) {
	ok := func() *http.Response { return reply(200, "ok") }
	busy := func() *http.Response { return reply(503, "") }
	for name, tc := range map[string]struct {
		method  string
		body    any
		opts    []RequestOption
		replies []func() *http.Response // nil means a broken connection
		tries   int
		waits   time.Duration
		fails   bool
	}{
		"GET":         {method: "GET", replies: []func() *http.Response{busy, busy, ok}, tries: 3},
		"GET broken":  {method: "GET", replies: []func() *http.Response{nil, ok}, tries: 2},
		"DELETE":      {method: "DELETE", replies: []func() *http.Response{busy, ok}, tries: 2},
		"POST":        {method: "POST", body: "b", replies: []func() *http.Response{busy, ok}, tries: 1, fails: true},
		"PATCH":       {method: "PATCH", body: "b", replies: []func() *http.Response{nil, ok}, tries: 1, fails: true},
		"POST safe":   {method: "POST", body: map[string]int{"a": 1}, opts: []RequestOption{WithRetrySafe()}, replies: []func() *http.Response{busy, busy, ok}, tries: 3},
		"400":         {method: "GET", replies: []func() *http.Response{func() *http.Response { return reply(400, "") }, ok}, tries: 1, fails: true},
		"exhausted":   {method: "GET", replies: []func() *http.Response{busy, busy, busy, busy, ok}, tries: 4, fails: true},
		"Retry-After": {method: "GET", replies: []func() *http.Response{func() *http.Response { return reply(429, "", "Retry-After", "2") }, ok}, tries: 2, waits: 2 * time.Second},
		"Retry-After as date": {method: "GET", replies: []func() *http.Response{func() *http.Response {
			return reply(503, "", "Retry-After", time.Now().Add(5*time.Second).UTC().Format(http.TimeFormat))
		}, ok}, tries: 2, waits: 4 * time.Second},
		"reader": {method: "PUT", body: io.MultiReader(strings.NewReader("b")), replies: []func() *http.Response{busy, ok}, tries: 1, fails: true},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var bodies []string
				log := &logtest.Recorder{}
				c := New(log, WithLogging(true), WithRetryCount(3), WithTransport(transport(func(r *http.Request) (*http.Response, error) {
					var b []byte
					if r.Body != nil {
						b, _ = io.ReadAll(r.Body)
					}
					bodies = append(bodies, string(b))
					next := tc.replies[len(bodies)-1]
					if next == nil {
						return nil, io.EOF
					}
					return next(), nil
				})))
				start := time.Now()
				_, err := c.Do(t.Context(), tc.method, "http://h/", tc.body, tc.opts...)
				if (err != nil) != tc.fails {
					t.Errorf("got %v", err)
				}
				if len(bodies) != tc.tries || len(slices.Compact(bodies)) != 1 {
					t.Errorf("got %d tries, bodies %q", len(bodies), bodies)
				}
				if took := time.Since(start); took < tc.waits {
					t.Errorf("waited %v", took)
				}
				if e := log.Entries(); len(e) != 1 || e[0].Fields["attempts"] != tc.tries {
					t.Errorf("got %s", log.Text())
				}
			})
		})
	}
}

// slow answers after headers, and its body takes that long again.
func slow(d time.Duration) transport {
	return func(r *http.Request) (*http.Response, error) {
		select {
		case <-time.After(d):
		case <-r.Context().Done():
			return nil, context.Cause(r.Context())
		}
		resp := reply(200, "")
		resp.Body = io.NopCloser(readerFunc(func([]byte) (int, error) {
			select {
			case <-time.After(d):
				return 0, io.EOF
			case <-r.Context().Done():
				return 0, context.Cause(r.Context())
			}
		}))
		return resp, nil
	}
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(p []byte) (int, error) { return f(p) }

func TestDo_Timeouts(t *testing.T) {
	for name, tc := range map[string]struct {
		client, request, server time.Duration
		retries                 int
		took                    time.Duration
		fails                   bool
	}{
		"client":                {client: time.Second, server: 2 * time.Second, took: time.Second, fails: true},
		"longer in the request": {client: time.Second, request: 5 * time.Second, server: 2 * time.Second, took: 4 * time.Second},
		"shorter in request":    {client: 10 * time.Second, request: time.Second, server: 2 * time.Second, took: time.Second, fails: true},
		"while reading":         {client: 3 * time.Second, server: 2 * time.Second, took: 3 * time.Second, fails: true},
		"per attempt":           {client: time.Second, server: 2 * time.Second, retries: 1, took: 2 * time.Second, fails: true},
		"none":                  {client: 0, server: time.Hour, took: 2 * time.Hour},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				log := &logtest.Recorder{}
				c := New(log, WithLogging(true), WithTimeout(tc.client), WithRetryCount(tc.retries), WithTransport(slow(tc.server)))
				var opts []RequestOption
				if tc.request > 0 {
					opts = append(opts, WithRequestTimeout(tc.request))
				}
				start := time.Now()
				_, err := c.Get(t.Context(), "http://h/", opts...)
				if errors.Is(err, context.DeadlineExceeded) != tc.fails || (err != nil) != tc.fails {
					t.Errorf("got %v", err)
				}
				// The wait between attempts is random, up to 100 ms.
				if took := time.Since(start); took < tc.took || took > tc.took+100*time.Millisecond {
					t.Errorf("took %v", took)
				}
				if tc.fails && len(log.Entries(logger.ErrorLevel)) != 1 {
					t.Errorf("got %s", log.Text())
				}
			})
		})
	}
}

func TestDo_CallerCancel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		log := &logtest.Recorder{}
		c := New(log, WithLogging(true), WithRetryCount(3), WithTransport(slow(time.Minute)))
		ctx, cancel := context.WithCancelCause(t.Context())
		time.AfterFunc(time.Second, func() { cancel(errors.New("the user left")) })
		if _, err := c.Get(ctx, "http://h/"); !errors.Is(err, context.Canceled) {
			t.Errorf("got %v", err)
		}
		if len(log.Entries(logger.WarningLevel)) != 1 || len(log.Entries()) != 1 {
			t.Errorf("got %s", log.Text())
		}
	})
}

func TestDo_Raw(t *testing.T) {
	var zipped bytes.Buffer
	zw := gzip.NewWriter(&zipped)
	_, _ = zw.Write([]byte(`{"name":"ana"}`))
	_ = zw.Close()
	var accept string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		accept = r.Header.Get("Accept-Encoding")
		w.Header().Set("Content-Encoding", "gzip")
		if r.URL.Path == "/fail" {
			w.WriteHeader(500)
		}
		_, _ = w.Write(zipped.Bytes())
	}))
	defer srv.Close()

	log := &logtest.Recorder{}
	opts := []ClientOption{WithBaseURL(srv.URL), WithLogging(true), WithBodyLogging(true)}
	c := New(log, opts...)
	raw := func(name string, resp *Response, err error, wantAccept string) {
		t.Helper()
		if err != nil || !bytes.Equal(resp.Body, zipped.Bytes()) || resp.Headers.Get("Content-Encoding") != "gzip" || accept != wantAccept {
			t.Errorf("%s: got %+v, %v, Accept-Encoding %q", name, resp, err, accept)
		}
	}
	resp, err := c.Get(t.Context(), "/", WithRawResponse(0))
	raw("request", resp, err, "identity")
	resp, err = c.Get(t.Context(), "/", WithRawResponse(0), WithHeader("accept-encoding", "gzip"))
	raw("explicit encoding", resp, err, "gzip")
	resp, err = New(log, append(opts, WithRawResponses())...).Get(t.Context(), "/")
	raw("client", resp, err, "identity")
	resp, err = c.Get(t.Context(), "/fail", WithRawResponse(0))
	if se, ok := errors.AsType[*StatusError](err); !ok || !bytes.Equal(se.Body, zipped.Bytes()) || !bytes.Equal(resp.Body, zipped.Bytes()) {
		t.Errorf("got %v", err)
	}
	for _, e := range log.Entries() {
		if _, ok := e.Fields["response_body"]; ok {
			t.Errorf("a raw body was logged: %v", e.Fields)
		}
	}

	resp, err = c.Get(t.Context(), "/", WithRawResponse(5))
	if !errors.Is(err, ErrResponseTooLarge) || resp == nil || resp.StatusCode != 200 || resp.Body != nil {
		t.Errorf("got %+v, %v", resp, err)
	}
	if _, err = c.Get(t.Context(), "/", WithRawResponse(int64(zipped.Len()))); err != nil {
		t.Errorf("the exact limit must pass: %v", err)
	}
	if _, err = New(nil, WithBaseURL(srv.URL), WithMaxResponseBytes(13)).Get(t.Context(), "/"); !errors.Is(err, ErrResponseTooLarge) {
		t.Errorf("the limit counts decompressed bytes: %v", err)
	}
	for _, o := range [][]RequestOption{nil, {WithHeader("Accept-Encoding", "gzip")}} {
		if resp, err = c.Get(t.Context(), "/", o...); err != nil || resp.String() != `{"name":"ana"}` {
			t.Errorf("without raw the body is decompressed: %+v, %v", resp, err)
		}
	}
}

func TestDo_BodyLogging(t *testing.T) {
	const body = `{"password":"abc","id":1}`
	log := &logtest.Recorder{}
	answer := body
	c := New(log, WithLogging(true), WithBodyLogging(true), WithSensitiveKeys("email"), WithTransport(transport(func(*http.Request) (*http.Response, error) { return reply(200, answer), nil })))
	last := func() map[string]any { e := log.Entries(); return e[len(e)-1].Fields }

	_, _ = c.Post(t.Context(), "http://h/", body)
	for _, field := range []string{"request_body", "response_body"} {
		s := fmt.Sprint(last()[field])
		if strings.Contains(s, "abc") || !strings.Contains(s, `"id":1`) {
			t.Errorf("%s: got %s", field, s)
		}
	}
	answer = `{"note":"` + strings.Repeat("ñ", 4000) + `","password":"abc"}`
	_, _ = c.Post(t.Context(), "http://h/", map[string]string{"email": "a@x.com"})
	if s := fmt.Sprint(last()["response_body"]); len(s) > 4<<10+10 || !strings.Contains(s, "ñ") || strings.ContainsRune(s, '\uFFFD') {
		t.Errorf("got %d bytes", len(s))
	}
	_, _ = c.Post(t.Context(), "http://h/", io.MultiReader(strings.NewReader("abc")))
	_, _ = c.Post(t.Context(), "http://h/", nil, WithFormData(map[string]string{"password": "abc"}))
	if text := log.Text(); strings.Contains(text, "abc") || strings.Contains(text, "a@x.com") {
		t.Errorf("leaked: %s", text)
	}
	_, _ = c.Post(t.Context(), "http://h/", body, WithRequestBodyLogging(false))
	if f := last(); f["request_body"] != nil || f["response_body"] != nil {
		t.Errorf("got %v", f)
	}
	lines := len(log.Entries())
	_, _ = c.Post(t.Context(), "http://h/", body, WithRequestLogging(false))
	if len(log.Entries()) != lines {
		t.Error("WithRequestLogging(false) must log nothing")
	}
}

func TestDo_URLs(t *testing.T) {
	var got string
	rt := WithTransport(transport(func(r *http.Request) (*http.Response, error) { got = r.URL.String(); return reply(200, ""), nil }))
	for _, tc := range []struct {
		base, url string
		opts      []RequestOption
		want      string
	}{
		{"https://h/api/", "/x", nil, "https://h/api/x"},
		{"https://h/api/", "x", nil, "https://h/api/x"},
		{"https://h/api", "", nil, "https://h/api"},
		{"https://h/api", "?a=1", nil, "https://h/api?a=1"},
		{"https://h/api", "items/a%2Fb:c", nil, "https://h/api/items/a%2Fb:c"},
		{"https://h/api", "a:b", nil, "https://h/api/a:b"},
		{"https://h/api", "//evil/x", nil, "https://h/api//evil/x"},
		{"https://h/api", "https://other/y", nil, "https://other/y"},
		{"https://h/api", "/go?to=https://other/y", nil, "https://h/api/go?to=https://other/y"},
		{"", "https://h/x?a=1", []RequestOption{WithQueryParam("b", "2")}, "https://h/x?a=1&b=2"},
		{"", "https://h/x", []RequestOption{WithQueryParam("codes", "a", "b")}, "https://h/x?codes=a&codes=b"},
		{"", "https://h/x", []RequestOption{WithQueryValues(url.Values{"codes": {"a", "b"}}), WithQueryParams(map[string]string{"z": "ñ &"})}, "https://h/x?codes=a&codes=b&z=%C3%B1+%26"},
		{"", "https://h/x#frag", []RequestOption{WithQueryParam("q", "old"), WithQueryParam("q", "new")}, "https://h/x?q=new#frag"},
	} {
		if _, err := New(nil, WithBaseURL(tc.base), rt).Get(t.Context(), tc.url, tc.opts...); err != nil || got != tc.want {
			t.Errorf("%q + %q: got %s, %v", tc.base, tc.url, got, err)
		}
	}
	if _, err := New(nil).Get(t.Context(), "/x"); err == nil {
		t.Error("a path without base must fail")
	}
}

func TestDo_BodyAndHeaders(t *testing.T) {
	type seen struct{ body, contentType, accept string }
	var got seen
	var req *http.Request
	c := New(nil, WithUserAgent("ua/1"), WithDefaultHeaders(map[string]string{"X-A": "default", "X-B": "default"}), WithTransport(transport(func(r *http.Request) (*http.Response, error) {
		req, got = r, seen{contentType: r.Header.Get("Content-Type"), accept: r.Header.Get("Accept")}
		if r.Body != nil {
			b, _ := io.ReadAll(r.Body)
			got.body = string(b)
		}
		return reply(200, "", "Set-Cookie", "a=1", "Set-Cookie", "b=2"), nil
	})))
	const js = "application/json"
	for name, tc := range map[string]struct {
		body any
		opts []RequestOption
		want seen
	}{
		"nil":          {nil, nil, seen{}},
		"string":       {"raw", nil, seen{"raw", js, js}},
		"bytes":        {[]byte("raw"), nil, seen{"raw", js, js}},
		"reader":       {strings.NewReader("raw"), []RequestOption{WithHeader("content-type", "text/csv")}, seen{"raw", "text/csv", ""}},
		"struct":       {map[string]int{"a": 1}, nil, seen{`{"a":1}`, js, js}},
		"custom types": {"<a/>", []RequestOption{WithHeaders(map[string]string{"Content-Type": "text/xml", "Accept": "*/*"})}, seen{"<a/>", "text/xml", "*/*"}},
		"xml struct": {struct {
			XMLName struct{} `xml:"a"`
			B       int      `xml:"b"`
		}{B: 1}, []RequestOption{WithHeader("Content-Type", "application/xml")}, seen{"<a><b>1</b></a>", "application/xml", "application/xml"}},
		"form": {"ignored", []RequestOption{WithFormData(map[string]string{"a": "1 2"}), WithFormData(map[string]string{"b": "3"})}, seen{"a=1+2&b=3", "application/x-www-form-urlencoded", ""}},
	} {
		if resp, err := c.Post(t.Context(), "http://h/", tc.body, tc.opts...); err != nil || got != tc.want {
			t.Errorf("%s: got %+v, %v", name, got, err)
		} else if len(resp.Headers.Values("Set-Cookie")) != 2 {
			t.Errorf("repeated headers are lost: %v", resp.Headers)
		}
	}
	if _, err := c.Get(t.Context(), "http://h/", WithHeader("x-b", "mine"), WithHeader("Host", "virtual")); err != nil {
		t.Fatal(err)
	}
	if h := req.Header; h.Get("User-Agent") != "ua/1" || h.Get("X-A") != "default" || !reflect.DeepEqual(h.Values("X-B"), []string{"mine"}) || req.Host != "virtual" {
		t.Errorf("got %v, host %s", h, req.Host)
	}
	if _, err := c.Post(t.Context(), "http://h/", func() {}); err == nil {
		t.Error("a body that is not JSON must fail")
	}
}

func TestDo_ReaderIsStreamed(t *testing.T) {
	pr, pw := io.Pipe()
	arrived := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadFull(r.Body, make([]byte, 5))
		close(arrived) // before the rest exists
		_, _ = io.Copy(io.Discard, r.Body)
	}))
	defer srv.Close()
	go func() {
		_, _ = pw.Write([]byte("first"))
		<-arrived
		_ = pw.Close()
	}()
	if _, err := New(nil).Put(t.Context(), srv.URL, pr); err != nil {
		t.Fatal(err)
	}
	// It is also closed if the request never starts.
	pr, pw = io.Pipe()
	_, _ = New(nil).Put(t.Context(), "http://[bad", pr)
	if _, err := pw.Write([]byte("x")); !errors.Is(err, io.ErrClosedPipe) {
		t.Errorf("got %v", err)
	}
}

func TestDo_Head(t *testing.T) {
	c := New(nil, WithMaxResponseBytes(10), WithTransport(transport(func(*http.Request) (*http.Response, error) {
		resp := reply(200, "", "Content-Length", "5000")
		resp.ContentLength = 5000 // the size that a GET would have
		return resp, nil
	})))
	if resp, err := c.Do(t.Context(), http.MethodHead, "http://h/", nil); err != nil || resp.Headers.Get("Content-Length") != "5000" {
		t.Errorf("got %+v, %v", resp, err)
	}
}

func TestDo_Cookies(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header.Get("Cookie"))
		http.SetCookie(w, &http.Cookie{Name: "session", Value: "ana"})
	}))
	defer srv.Close()
	c := New(nil)
	_, _ = c.Get(t.Context(), srv.URL)
	_, _ = c.Get(t.Context(), srv.URL)
	if !reflect.DeepEqual(got, []string{"", ""}) {
		t.Errorf("the cookie of one call reached another: %q", got)
	}
}

func TestDo_Tracing(t *testing.T) {
	spans := recordSpans(t)
	var parents []string
	statuses := []int{503, 200, 404}
	c := New(nil, WithBaseURL("https://api.test:8443"), WithRetryCount(2), WithServiceName("payments"), WithTransport(transport(func(r *http.Request) (*http.Response, error) {
		parents = append(parents, r.Header.Get("traceparent"))
		return reply(statuses[len(parents)-1], ""), nil
	})))
	_, _ = c.Get(t.Context(), "/x?token=abc")
	_, _ = c.Get(t.Context(), "/missing")
	ended := spans.Ended()
	if len(ended) != 3 {
		t.Fatalf("got %d spans", len(ended))
	}
	for i, s := range ended {
		if s.SpanKind() != trace.SpanKindClient || !strings.Contains(parents[i], s.SpanContext().SpanID().String()) {
			t.Errorf("span %d: %v, traceparent %q", i, s.SpanKind(), parents[i])
		}
		attrs := map[string]string{}
		for _, a := range s.Attributes() {
			attrs[string(a.Key)] = a.Value.String()
		}
		resend := map[int]string{1: "1"}[i]
		if attrs["http.response.status_code"] != fmt.Sprint(statuses[i]) || attrs["http.request.resend_count"] != resend ||
			attrs["server.address"] != "api.test" || attrs["server.port"] != "8443" || attrs["peer.service"] != "payments" {
			t.Errorf("span %d: %v", i, attrs)
		}
		if failed := s.Status().Code.String() == "Error"; failed != (statuses[i] >= 400) {
			t.Errorf("span %d: %v", i, s.Status())
		}
	}
	if strings.Contains(spanText(spans), "abc") {
		t.Error("the token is in the span")
	}
}

func TestDo_Verbs(t *testing.T) {
	var got string
	c := New(nil, WithTransport(transport(func(r *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(r.Body)
		got = r.Method + " " + string(b)
		return reply(200, ""), nil
	})))
	for method, call := range map[string]func(context.Context, string, any, ...RequestOption) (*Response, error){
		"POST": c.Post, "PUT": c.Put, "PATCH": c.Patch, "DELETE": c.Delete,
	} {
		if _, err := call(t.Context(), "http://h/", "b"); err != nil || got != method+" b" {
			t.Errorf("%s: got %q, %v", method, got, err)
		}
	}
}

// The same fields as in the services of the other languages.
func TestLog_SharedContract(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	log := &logtest.Recorder{}
	c := New(log, WithLogging(true), WithServiceName("payments"))
	_, _ = c.Get(t.Context(), srv.URL)
	srv.Close()
	_, _ = c.Get(t.Context(), srv.URL)
	lines := log.Entries()
	if len(lines) != 2 || lines[0].Step != "http.client" || lines[0].Fields["client"] != "payments" || lines[0].Fields["status"] != 204 {
		t.Fatalf("got %+v", lines)
	}
	if d, ok := lines[0].Fields["duration_ms"].(float64); !ok || d <= 0 {
		t.Errorf("duration_ms: got %v", lines[0].Fields["duration_ms"])
	}
	if _, ok := lines[1].Fields["status"]; ok {
		t.Error("without an answer there is no status")
	}
}
