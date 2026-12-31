package telemetry_test

import (
	"context"
	"log"

	"github.com/juanMaAV92/go-utils/telemetry"
	"go.opentelemetry.io/otel"
)

func Example() {
	ctx := context.Background()
	shutdown, err := telemetry.InitTelemetry(ctx, telemetry.Config{
		ServiceName: "orders", Environment: "production", Endpoint: "collector.internal:4317", SampleRate: 0.1,
	})
	if err != nil {
		log.Fatal(err)
	}
	defer shutdown(ctx) //nolint:errcheck // it sends what is pending

	_, span := otel.Tracer("orders").Start(ctx, "import")
	defer span.End()
}
