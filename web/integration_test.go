package web_test

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/juanMaAV92/go-utils/httpclient"
	"github.com/juanMaAV92/go-utils/identity"
	"github.com/juanMaAV92/go-utils/internal/logtest"
	"github.com/juanMaAV92/go-utils/logger"
	"github.com/juanMaAV92/go-utils/web"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// A service with every middleware calls another one, which fails. The 500 leaves its
// cause in the log, and the credential that travels everywhere is seen nowhere.
func TestService_NoSecretsAnywhere(t *testing.T) {
	const secret = "ZQSECRETZQ"
	spans, previous := tracetest.NewSpanRecorder(), otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans)))
	defer otel.SetTracerProvider(previous)

	var arrived string
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		arrived = r.Header.Get("Authorization") + r.URL.RawQuery + string(b)
		w.Header().Set("X-Api-Key", secret)
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = fmt.Fprintf(w, `{"code":"OOPS","messages":["token=%s"],"password":"%s"}`, secret, secret)
	}))
	defer other.Close()

	log := &logtest.Recorder{}
	payments := httpclient.New(log, httpclient.WithBaseURL(other.URL), httpclient.WithServiceName("payments"),
		httpclient.WithLogging(true), httpclient.WithBodyLogging(true))
	limiter, err1 := web.NewMemoryLimiter(100, time.Minute)
	cors, err2 := web.CORS(web.CORSConfig{AllowedOrigins: []string{"https://app.test"}})
	key, err3 := web.InternalKey("X-Internal-Key", secret)
	if err := errors.Join(err1, err2, err3); err != nil {
		t.Fatal(err)
	}

	mux := web.NewMux(log)
	mux.Use(web.Trace(), web.RequestID(), web.RealIP(nil), web.AccessLog(log), web.Recover(log),
		web.SecurityHeaders(web.SecurityConfig{}), web.CacheControl("no-store"), cors,
		web.RateLimit(limiter, web.ByIP, log), key, identity.Middleware(identity.HeaderConfig{}))
	mux.Handle("POST /pay/{id}", func(w http.ResponseWriter, r *http.Request) error {
		in, err := web.Bind[map[string]string](r)
		if err != nil {
			return err
		}
		token := r.URL.Query().Get("token")
		out, err := httpclient.Call[map[string]any](r.Context(), payments, http.MethodPost, "/charge?access_token="+token, in,
			append(identity.ToRequestOptions(r.Context()), httpclient.WithAuthToken(token))...)
		if err != nil {
			return fmt.Errorf("charge: %w", err)
		}
		return web.JSON(w, http.StatusOK, out)
	}, identity.RequireCapability("pay:create"))

	r := httptest.NewRequest(http.MethodPost, "/pay/7?token="+secret, strings.NewReader(`{"password":"`+secret+`"}`))
	for k, v := range map[string]string{
		"Authorization": "Bearer " + secret, "Content-Type": "application/json", "X-Internal-Key": secret, "Cookie": "session=" + secret,
		"X-User-Code": "u1", "X-User-Permissions": "pay:create", "Origin": "https://app.test",
	} {
		r.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, r)

	if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "INTERNAL_ERROR") {
		t.Fatalf("got %d %s", rec.Code, rec.Body)
	}
	if strings.Count(arrived, secret) != 3 {
		t.Fatalf("the credential must reach the other service: %q", arrived)
	}
	causes := slices.DeleteFunc(log.Entries(), func(e logtest.Entry) bool { return e.Step != "web.error" })
	if len(causes) != 1 || causes[0].Level != logger.ErrorLevel || causes[0].Fields["error"] != "charge: httpclient: POST payments returned 500" {
		t.Errorf("the 500 must leave its cause: %s", log.Text())
	}
	if len(log.Entries()) != 3 || len(spans.Ended()) != 2 {
		t.Errorf("got %d lines and %d spans", len(log.Entries()), len(spans.Ended()))
	}
	seen := log.Text() + fmt.Sprint(rec.Header(), rec.Body)
	for _, s := range spans.Ended() {
		seen += fmt.Sprintf("%s %+v %+v %+v\n", s.Name(), s.Attributes(), s.Events(), s.Status())
	}
	if strings.Contains(seen, secret) {
		t.Errorf("the credential leaked: %s", seen)
	}
}
