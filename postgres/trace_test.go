package postgres

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/juanMaAV92/go-utils/logger"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

// record keeps the spans from now on.
func record(t *testing.T) *tracetest.SpanRecorder {
	t.Helper()
	spans := tracetest.NewSpanRecorder()
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans)))
	t.Cleanup(func() { otel.SetTracerProvider(previous) })
	return spans
}

func attributes(s sdktrace.ReadOnlySpan) map[attribute.Key]string {
	out := map[attribute.Key]string{}
	for _, a := range s.Attributes() {
		out[a.Key] = a.Value.String()
	}
	return out
}

func TestTrace(t *testing.T) {
	spans := record(t)
	db, _ := open(t, "")
	before := len(spans.Ended())
	ctx, parent := otel.Tracer("test").Start(t.Context(), "parent")
	if _, err := One[int](ctx, db, "\n -- the first\n SELECT 1\n WHERE false"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	_, _ = Exec(ctx, db, "delete from nowhere")
	ended := spans.Ended()[before:]
	if len(ended) != 2 {
		t.Fatalf("%d spans", len(ended))
	}
	got := attributes(ended[0])
	if ended[0].Name() != "SELECT" || ended[0].Status().Code == codes.Error || ended[0].Parent().SpanID() != parent.SpanContext().SpanID() {
		t.Errorf("got %s, %v, %v", ended[0].Name(), ended[0].Status(), ended[0].Parent())
	}
	for key, want := range map[attribute.Key]string{
		"db.system.name": "postgresql", "db.namespace": db.cfg.Name, "db.operation.name": "SELECT",
		"server.address": db.cfg.Host, "db.query.text": "-- the first SELECT 1 WHERE false",
	} {
		if got[key] != want {
			t.Errorf("%s = %q", key, got[key])
		}
	}
	if ended[1].Name() != "DELETE" || ended[1].Status().Code != codes.Error || ended[1].Status().Description != "42P01" {
		t.Errorf("got %s, %v", ended[1].Name(), ended[1].Status())
	}
}

func TestTrace_NoValues(t *testing.T) {
	spans := record(t)
	db, _ := open(t, "")
	_, _ = One[string](t.Context(), db, "SELECT $1::text", "hunter2")
	_, _ = Exec(t.Context(), db, "SELECT $1::text::uuid", "hunter2")
	_, _ = Exec(t.Context(), db, "SELECT $1::int4", struct{ A string }{"hunter2"})
	_, _ = One[int](t.Context(), db, "SELECT $1::text", "hunter2")
	for _, s := range spans.Ended() {
		text := fmt.Sprint(s.Name(), s.Attributes(), s.Status())
		for _, e := range s.Events() {
			text += fmt.Sprint(e.Name, e.Attributes)
		}
		if strings.Contains(text, "hunter2") {
			t.Errorf("got %s", text)
		}
	}
}

func TestSlowQuery(t *testing.T) {
	db, log := open(t, "", func(c *Config) { c.SlowQuery = time.Nanosecond })
	before := len(log.Entries())
	if _, err := Exec(t.Context(), db, "SELECT $1::text", "hunter2"); err != nil {
		t.Fatal(err)
	}
	got := log.Entries(logger.WarningLevel)[before:]
	if len(got) != 1 || got[0].Step != "postgres.query" || got[0].Fields["sql"] != "SELECT $1::text" || got[0].Fields["duration_ms"] == nil {
		t.Errorf("got %+v", got)
	}
	if strings.Contains(log.Text(), "hunter2") {
		t.Errorf("got %s", log.Text())
	}

	db, log = open(t, "")
	if _, err := Exec(t.Context(), db, "SELECT 1"); err != nil || len(log.Entries()) != 0 {
		t.Errorf("without a threshold: %v, %s", err, log.Text())
	}
}

func TestTrace_LongSQL(t *testing.T) {
	spans := record(t)
	db, _ := open(t, "")
	if _, err := Exec(t.Context(), db, "SELECT '"+strings.Repeat("ñ", 3000)+"'"); err != nil {
		t.Fatal(err)
	}
	ended := spans.Ended()
	if got := attributes(ended[len(ended)-1])["db.query.text"]; len(got) < 2000 || len(got) > 2100 || !strings.HasSuffix(got, "ñ…") {
		t.Errorf("%d bytes, ends in %q", len(got), got[max(0, len(got)-10):])
	}
}

func TestOperation(t *testing.T) {
	for sql, want := range map[string]string{
		"select 1": "SELECT", "  (SELECT 1)": "SELECT", "/* a */ -- b\nInsert into x": "INSERT",
		"WITH a AS (SELECT 1) SELECT": "WITH", "": "QUERY", "-- only": "QUERY", "/* open": "QUERY", ";": "QUERY",
	} {
		if got := operation(sql); got != want {
			t.Errorf("%q: got %s", sql, got)
		}
	}
}
