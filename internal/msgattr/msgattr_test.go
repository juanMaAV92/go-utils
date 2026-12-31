package msgattr

import (
	"context"
	"strconv"
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

func traced(t *testing.T) context.Context {
	t.Helper()
	before := otel.GetTextMapPropagator()
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() { otel.SetTextMapPropagator(before) })
	state, err := trace.ParseTraceState("a=b")
	if err != nil {
		t.Fatal(err)
	}
	return trace.ContextWithSpanContext(t.Context(), trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: trace.TraceID{1}, SpanID: trace.SpanID{2}, TraceFlags: trace.FlagsSampled, TraceState: state,
	}))
}

func attrs(n int) map[string]string {
	out := map[string]string{}
	for i := range n {
		out["k"+strconv.Itoa(i)] = "v"
	}
	return out
}

func TestWithTrace_Limit(t *testing.T) {
	ctx := traced(t)
	for own, want := range map[int]struct {
		total  int
		traced bool
		fails  bool
	}{0: {2, true, false}, 8: {10, true, false}, 9: {9, false, false}, 10: {10, false, false}, 11: {0, false, true}} {
		mine := attrs(own)
		all, ok, err := WithTrace(ctx, mine)
		if len(all) != want.total || ok != want.traced || (err != nil) != want.fails {
			t.Errorf("%d: got %d, %t, %v", own, len(all), ok, err)
		}
		if len(mine) != own {
			t.Error("it changed the map of the caller")
		}
	}
	if all, ok, err := WithTrace(t.Context(), nil); len(all) != 0 || !ok || err != nil {
		t.Errorf("without a trace: got %v, %t, %v", all, ok, err)
	}
	for _, bad := range []map[string]string{{"": "v"}, {"k": ""}} {
		if _, _, err := WithTrace(ctx, bad); err == nil {
			t.Errorf("%v was accepted", bad)
		}
	}
}

func TestExtract(t *testing.T) {
	ctx := traced(t)
	all, _, err := WithTrace(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	got := trace.SpanContextFromContext(Extract(t.Context(), all))
	if want := trace.SpanContextFromContext(ctx); got.TraceID() != want.TraceID() || got.SpanID() != want.SpanID() || !got.IsRemote() {
		t.Errorf("got %+v", got)
	}
	if trace.SpanContextFromContext(Extract(t.Context(), nil)).IsValid() {
		t.Error("there was no trace")
	}
}
