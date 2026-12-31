package soap

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/juanMaAV92/go-utils/httpclient"
	"github.com/juanMaAV92/go-utils/internal/logtest"
	"github.com/juanMaAV92/go-utils/logger"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

type getUser struct {
	XMLName struct{} `xml:"urn:users GetUser"`
	ID      string   `xml:"id"`
}

type userReply struct {
	XMLName struct{} `xml:"urn:users GetUserResponse"`
	Name    string   `xml:"urn:users name"`
}

const userXML = `<GetUserResponse xmlns="urn:users"><name>Ana</name></GetUserResponse>`

func envelope(body string) string {
	return `<?xml version="1.0" encoding="utf-8"?><s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Header><Body>no</Body></s:Header><s:Body>` + body + `</s:Body></s:Envelope>`
}

func faultXML(text string) string {
	return envelope(`<s:Fault><faultcode>s:Server</faultcode><faultstring>` + text + `</faultstring><detail><reason>` + text + `</reason></detail></s:Fault>`)
}

// serve answers with status, contentType and body, and returns a client for it.
func serve(t *testing.T, status int, contentType, body string, opts ...Option) (Client, *logtest.Recorder) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", contentType)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	log := &logtest.Recorder{}
	return NewClient(httpclient.New(log, httpclient.WithLogging(true), httpclient.WithBodyLogging(true)), log, srv.URL, opts...), log
}

func TestCall_Success(t *testing.T) {
	var got string
	var header http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got, header = string(b), r.Header
		_, _ = io.WriteString(w, envelope(userXML))
	}))
	defer srv.Close()
	c := NewClient(httpclient.New(nil), nil, srv.URL)
	var out userReply
	resp, err := c.Call(t.Context(), "urn:users/Get", getUser{ID: "a<b"}, &out)
	if err != nil || out.Name != "Ana" || len(resp.Attachments) != 0 {
		t.Fatalf("got %+v, %+v, %v", out, resp, err)
	}
	want := `<?xml version="1.0" encoding="utf-8"?><soap:Envelope xmlns:soap="http://schemas.xmlsoap.org/soap/envelope/"><soap:Body><GetUser xmlns="urn:users"><id>a&lt;b</id></GetUser></soap:Body></soap:Envelope>`
	if got != want {
		t.Errorf("sent %s", got)
	}
	if header.Get("SOAPAction") != `"urn:users/Get"` || header.Get("Content-Type") != "text/xml; charset=utf-8" {
		t.Errorf("got %v", header)
	}
	if _, err := c.Call(t.Context(), "a", getUser{}, nil); err != nil {
		t.Errorf("a nil respBody ignores the body: %v", err)
	}
	if _, err := c.Call(t.Context(), "a", func() {}, nil); err == nil {
		t.Error("a body that is not XML must fail")
	}
}

func TestCall_Fault(t *testing.T) {
	for _, status := range []int{200, 500} {
		c, log := serve(t, status, "text/xml", faultXML("clave abc"))
		resp, err := c.Call(t.Context(), "a", getUser{}, &userReply{})
		f, ok := errors.AsType[*Fault](err)
		if !ok || resp != nil || *f != (Fault{Code: "s:Server", String: "clave abc", Detail: "<reason>clave abc</reason>"}) {
			t.Errorf("%d: got %+v, %v", status, f, err)
		}
		if len(log.Entries(logger.ErrorLevel)) != 0 || !strings.Contains(log.Text(), "soap fault") {
			t.Errorf("%d: a fault is a warning: %s", status, log.Text())
		}
	}
}

func TestCall_HTTPError(t *testing.T) {
	for _, body := range []string{"", "<html>clave abc</html>", envelope(userXML)} {
		c, log := serve(t, 503, "text/html", body)
		_, err := c.Call(t.Context(), "a", getUser{}, &userReply{})
		if e, ok := errors.AsType[*HTTPError](err); !ok || e.Status != 503 {
			t.Errorf("got %v", err)
		}
		if len(log.Entries(logger.ErrorLevel)) != 1 {
			t.Errorf("got %s", log.Text())
		}
	}
}

func TestCall_DecodeError(t *testing.T) {
	for name, body := range map[string]string{
		"html":           "<html>clave abc</html>",
		"empty":          "",
		"empty body":     envelope(""),
		"no body":        `<Envelope></Envelope>`,
		"cut":            strings.TrimSuffix(envelope(userXML), "</s:Envelope>"),
		"other response": envelope(`<Other xmlns="urn:users">clave abc</Other>`),
		"bad encoding":   strings.Replace(envelope(userXML), "utf-8", "clave-abc", 1),
	} {
		c, log := serve(t, 200, "text/xml", body)
		_, err := c.Call(t.Context(), "a", getUser{}, &userReply{})
		if _, ok := errors.AsType[*DecodeError](err); !ok || strings.Contains(err.Error()+log.Text(), "abc") {
			t.Errorf("%s: got %v, %s", name, err, log.Text())
		}
	}
	c, _ := serve(t, 200, "text/xml", envelope("<n xmlns=''>abc</n>"))
	var n struct {
		Value int `xml:",chardata"`
	}
	if _, err := c.Call(t.Context(), "a", getUser{}, &n); err == nil || strings.Contains(err.Error(), "abc") {
		t.Errorf("got %v", err)
	}
}

func TestCall_TransportError(t *testing.T) {
	handler := func(h http.HandlerFunc) string {
		srv := httptest.NewServer(h)
		t.Cleanup(srv.Close)
		return srv.URL
	}
	tlsServer := httptest.NewUnstartedServer(http.NotFoundHandler())
	tlsServer.Config.ErrorLog = nil
	tlsServer.StartTLS()
	defer tlsServer.Close()
	noDNS := httpclient.WithTransport(&http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		return nil, &net.DNSError{Err: "no such host", Name: "h"}
	}})
	neverDials := httpclient.WithTransport(&http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}})
	short := httpclient.WithTimeout(50 * time.Millisecond)
	refused := "http://127.0.0.1:1"

	for name, tc := range map[string]struct {
		url  string
		opt  httpclient.ClientOption
		sent bool
	}{
		"refused":       {refused, nil, false},
		"dns":           {"http://h", noDNS, false},
		"certificate":   {tlsServer.URL, nil, false},
		"dial too slow": {"http://h", neverDials, false},
		"no trace, refused": {"http://h", httpclient.WithTransport(transport(func(*http.Request) (*http.Response, error) {
			return nil, &net.OpError{Op: "dial", Err: errors.New("refused")}
		})), false},
		"no trace, other": {"http://h", httpclient.WithTransport(transport(func(*http.Request) (*http.Response, error) { return nil, io.EOF })), true},
		"cut": {handler(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "1000")
			_, _ = io.WriteString(w, "<Envelope>")
		}), nil, true},
		"no answer": {handler(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }), nil, true},
		"timeout": {"http://h", httpclient.WithTransport(transport(func(r *http.Request) (*http.Response, error) {
			hooks := httptrace.ContextClientTrace(r.Context())
			hooks.GetConn("h:80")
			hooks.GotConn(httptrace.GotConnInfo{})
			<-r.Context().Done()
			return nil, r.Context().Err()
		})), true},
		"redirect to nowhere": {handler(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, refused, http.StatusTemporaryRedirect)
		}), nil, true},
	} {
		opts := []httpclient.ClientOption{}
		if tc.opt != nil {
			opts = append(opts, tc.opt)
		} else {
			opts = append(opts, httpclient.WithTimeout(10*time.Second))
		}
		if name == "dial too slow" || name == "timeout" {
			opts = append(opts, short)
		}
		log := &logtest.Recorder{}
		_, err := NewClient(httpclient.New(nil, opts...), log, tc.url).Call(t.Context(), "a", getUser{}, nil)
		if e, ok := errors.AsType[*TransportError](err); !ok || e.Sent != tc.sent || e.Err == nil {
			t.Errorf("%s: got %v", name, err)
		}
		if len(log.Entries(logger.ErrorLevel)) != 1 {
			t.Errorf("%s: got %s", name, log.Text())
		}
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := NewClient(httpclient.New(nil), nil, refused).Call(ctx, "a", getUser{}, nil)
	if e, ok := errors.AsType[*TransportError](err); !ok || e.Sent || !errors.Is(err, context.Canceled) {
		t.Errorf("canceled before: got %v", err)
	}
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestCall_ResponseTooLarge(t *testing.T) {
	c, _ := serve(t, 200, "text/xml", envelope(userXML), WithMaxResponseBytes(20))
	_, err := c.Call(t.Context(), "a", getUser{}, nil)
	if e, ok := errors.AsType[*TransportError](err); !ok || !e.Sent || !errors.Is(err, httpclient.ErrResponseTooLarge) {
		t.Errorf("got %v", err)
	}
}

func TestCall_NeverRetries(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { calls++; w.WriteHeader(503) }))
	defer srv.Close()
	_, _ = NewClient(httpclient.New(nil, httpclient.WithRetryCount(3)), nil, srv.URL).Call(t.Context(), "a", getUser{}, nil)
	if calls != 1 {
		t.Errorf("got %d calls", calls)
	}
}

func TestCall_MTOM(t *testing.T) {
	binary := string([]byte{0, 1, 0xff, '\r', '\n', 0xfe})
	encoded := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("pdf", 60)))
	part := func(id, encoding, body string) string {
		return "--B\r\nContent-ID: <" + id + ">\r\nContent-Transfer-Encoding: " + encoding + "\r\n\r\n" + body + "\r\n"
	}
	root := part("root", "8bit", envelope(userXML))
	files := part("bin", "binary", binary) + part("b64", "Base64", encoded[:76]+"\r\n"+encoded[76:])
	want := map[string][]byte{"bin": []byte(binary), "b64": []byte(strings.Repeat("pdf", 60))}
	for name, tc := range map[string]struct{ start, body string }{
		"by start":     {`; start="<root>"`, files + root},
		"by first":     {"", root + files},
		"start quoted": {`; type="application/xop+xml"; start="root"`, files + root},
	} {
		c, _ := serve(t, 200, `multipart/related; boundary=B`+tc.start, tc.body+"--B--\r\n")
		var out userReply
		resp, err := c.Call(t.Context(), "a", getUser{}, &out)
		if err != nil || out.Name != "Ana" || !reflect.DeepEqual(resp.Attachments, want) {
			t.Errorf("%s: got %+v, %+v, %v", name, out, resp, err)
		}
	}
	for name, tc := range map[string]struct{ start, body string }{
		"no root": {`; start="<other>"`, root + "--B--\r\n"},
		"cut":     {"", root},
	} {
		c, _ := serve(t, 200, `multipart/related; boundary=B`+tc.start, tc.body)
		_, err := c.Call(t.Context(), "a", getUser{}, nil)
		if _, ok := errors.AsType[*DecodeError](err); !ok {
			t.Errorf("%s: got %v", name, err)
		}
	}
	c, _ := serve(t, 500, `multipart/related; boundary=B`, part("root", "8bit", faultXML("x"))+"--B--\r\n")
	if _, err := c.Call(t.Context(), "a", getUser{}, nil); !strings.Contains(fmt.Sprint(err), "s:Server") {
		t.Errorf("a fault in multipart: got %v", err)
	}
}

func TestCall_Namespaces(t *testing.T) {
	body := `<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/" xmlns:u="urn:users"><s:Body><u:GetUserResponse><u:name>  Ana </u:name></u:GetUserResponse></s:Body></s:Envelope>`
	c, _ := serve(t, 200, "text/xml", body)
	var out userReply
	if _, err := c.Call(t.Context(), "a", getUser{}, &out); err != nil || out.Name != "  Ana " {
		t.Errorf("got %+v, %v", out, err)
	}
}

func TestCall_Latin1(t *testing.T) {
	for _, name := range []string{"ISO-8859-1", "latin1"} {
		body := strings.NewReplacer("utf-8", name, "Ana", "Mu\xf1oz").Replace(envelope(userXML))
		c, _ := serve(t, 200, "text/xml", body)
		var out userReply
		if _, err := c.Call(t.Context(), "a", getUser{}, &out); err != nil || out.Name != "Muñoz" {
			t.Errorf("%s: got %+v, %v", name, out, err)
		}
	}
}

func TestCall_HidesServerText(t *testing.T) {
	rec, previous := tracetest.NewSpanRecorder(), otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	defer otel.SetTracerProvider(previous)
	c, log := serve(t, 500, "text/xml", faultXML("clave abc"))
	_, err := c.Call(t.Context(), "a", getUser{ID: "abc"}, nil)
	var spans bytes.Buffer
	for _, s := range rec.Ended() {
		fmt.Fprintf(&spans, "%+v %+v %+v", s.Attributes(), s.Events(), s.Status())
	}
	if all := err.Error() + log.Text() + spans.String(); strings.Contains(all, "abc") || len(rec.Ended()) == 0 {
		t.Errorf("leaked: %s", all)
	}
}

// silent is a badly configured test double: it answers without a response.
type silent struct {
	httpclient.Client
	err error
}

func (s silent) Post(context.Context, string, any, ...httpclient.RequestOption) (*httpclient.Response, error) {
	return nil, s.err
}

func TestCall_NilResponse(t *testing.T) {
	for _, given := range []error{nil, &httpclient.StatusError{StatusCode: 500}} {
		_, err := NewClient(silent{err: given}, nil, "http://h/").Call(t.Context(), "a", getUser{}, nil)
		if _, ok := errors.AsType[*TransportError](err); !ok {
			t.Errorf("given %v, got %v", given, err)
		}
	}
}

func TestCall_CancelledIsAWarning(t *testing.T) {
	c, log := serve(t, 200, "text/xml", envelope(userXML))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := c.Call(ctx, "a", getUser{}, nil); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
	if len(log.Entries(logger.WarningLevel)) != 1 || len(log.Entries()) != 1 {
		t.Errorf("got %s", log.Text())
	}
}
