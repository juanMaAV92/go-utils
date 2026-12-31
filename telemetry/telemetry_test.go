package telemetry

import (
	"context"
	"net"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracegrpc"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
	coltrace "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
)

// If a caller decided not to sample, its services must not export loose spans.
func TestResolveSampler_FullRespectsParent(t *testing.T) {
	parent := trace.NewSpanContext(trace.SpanContextConfig{TraceID: trace.TraceID{1}, SpanID: trace.SpanID{1}, Remote: true})
	unsampled := trace.ContextWithRemoteSpanContext(context.Background(), parent)
	for _, rate := range []float64{0, 1} {
		s := resolveSampler(rate)
		if got := s.ShouldSample(sdktrace.SamplingParameters{ParentContext: unsampled, TraceID: parent.TraceID()}).Decision; got != sdktrace.Drop {
			t.Errorf("rate %v with an unsampled parent: got %v, want Drop", rate, got)
		}
		if got := s.ShouldSample(sdktrace.SamplingParameters{ParentContext: context.Background(), TraceID: parent.TraceID()}).Decision; got != sdktrace.RecordAndSample {
			t.Errorf("rate %v without a parent: got %v, want RecordAndSample", rate, got)
		}
	}
}

func TestResolveSampler_Partial(t *testing.T) {
	s := resolveSampler(0.5)
	// ParentBased so an upstream sampling decision is honored across services.
	want := sdktrace.ParentBased(sdktrace.TraceIDRatioBased(0.5))
	if s.Description() != want.Description() {
		t.Errorf("rate=0.5 sampler = %q, want %q", s.Description(), want.Description())
	}
}

func TestInitTelemetry_NoEndpoint(t *testing.T) {
	shutdown, err := InitTelemetry(context.Background(), Config{
		ServiceName: "test-service",
		Environment: "test",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if shutdown == nil {
		t.Fatal("shutdown func should not be nil")
	}
	if err := shutdown(context.Background()); err != nil {
		t.Errorf("shutdown returned error: %v", err)
	}
}

func TestInitTelemetry_WithSampleRate(t *testing.T) {
	shutdown, err := InitTelemetry(context.Background(), Config{
		ServiceName: "test-service",
		Environment: "test",
		SampleRate:  0.1,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	_ = shutdown(context.Background())
}

type collector struct {
	coltrace.UnimplementedTraceServiceServer
	headers chan metadata.MD
}

func (c *collector) Export(ctx context.Context, _ *coltrace.ExportTraceServiceRequest) (*coltrace.ExportTraceServiceResponse, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	select {
	case c.headers <- md:
	default:
	}
	return &coltrace.ExportTraceServiceResponse{}, nil
}

func TestInitTelemetry_ExporterOptions(t *testing.T) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	c := &collector{headers: make(chan metadata.MD, 1)}
	srv := grpc.NewServer()
	coltrace.RegisterTraceServiceServer(srv, c)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	shutdown, err := InitTelemetry(ctx, Config{
		ServiceName:     "svc",
		Endpoint:        lis.Addr().String(),
		Insecure:        true,
		ExporterOptions: []otlptracegrpc.Option{otlptracegrpc.WithHeaders(map[string]string{"x-tenant": "acme"})},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, span := otel.Tracer("test").Start(ctx, "op")
	span.End()
	if err := shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case md := <-c.headers:
		if got := md.Get("x-tenant"); len(got) != 1 || got[0] != "acme" {
			t.Errorf("header = %v", got)
		}
	default:
		t.Error("nothing was exported")
	}
}
