package web

import (
	stderrors "errors"
	"fmt"
	"strings"
	"testing"

	"github.com/juanMaAV92/go-utils/internal/logtest"
	"net/http"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

func recordSpans(t *testing.T) *tracetest.SpanRecorder {
	t.Helper()
	rec := tracetest.NewSpanRecorder()
	oldTP, oldProp := otel.GetTracerProvider(), otel.GetTextMapPropagator()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() { otel.SetTracerProvider(oldTP); otel.SetTextMapPropagator(oldProp) })
	return rec
}

func TestTrace(t *testing.T) {
	rec := recordSpans(t)
	log := &logtest.Recorder{}
	m := NewMux(log)
	m.Use(Trace(), Recover(log))
	var inside trace.SpanContext
	m.Handle("GET /users/{id}", func(w http.ResponseWriter, r *http.Request) error {
		inside = trace.SpanContextFromContext(r.Context())
		return ok(w, r)
	})
	m.Handle("GET /fail", func(http.ResponseWriter, *http.Request) error { return stderrors.New("db: password=abc refused") })
	m.Handle("GET /panic", panics("boom"))

	const parent = "4bf92f3577b34da6a3ce929d0e0e4736"
	w := serve(m, "GET", "/users/7?token=abc", "", "traceparent", "00-"+parent+"-00f067aa0ba902b7-01")
	if got := w.Header().Get("X-Trace-Id"); got != parent {
		t.Errorf("X-Trace-Id: got %q", got)
	}
	serve(m, "GET", "/nothing", "")
	serve(m, "GET", "/fail", "")
	serve(m, "GET", "/panic", "")

	spans := rec.Ended()
	if len(spans) != 4 {
		t.Fatalf("got %d spans", len(spans))
	}
	first := spans[0]
	if first.SpanContext().TraceID().String() != parent || first.SpanKind() != trace.SpanKindServer || !inside.Equal(first.SpanContext()) {
		t.Errorf("got trace %s, kind %s", first.SpanContext().TraceID(), first.SpanKind())
	}
	for i, want := range []struct {
		name   string
		route  string
		status string
		code   codes.Code
	}{
		{"GET /users/{id}", "/users/{id}", "200", codes.Unset},
		{"GET", "", "404", codes.Unset},
		{"GET /fail", "/fail", "500", codes.Error},
		{"GET /panic", "/panic", "500", codes.Error},
	} {
		attrs := map[string]string{}
		for _, a := range spans[i].Attributes() {
			attrs[string(a.Key)] = a.Value.String()
		}
		if spans[i].Name() != want.name || attrs["http.route"] != want.route || attrs["http.response.status_code"] != want.status || spans[i].Status().Code != want.code {
			t.Errorf("span %d: got %q %v %v, want %+v", i, spans[i].Name(), attrs, spans[i].Status(), want)
		}
		if all := fmt.Sprint(spans[i].Attributes(), spans[i].Events(), spans[i].Status()); strings.Contains(all, "abc") {
			t.Errorf("a credential reached the span: %s", all)
		}
	}
	if len(spans[2].Events()) != 1 {
		t.Error("the span of a 5xx carries its cause")
	}
}
