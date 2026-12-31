# telemetry

Configura las trazas de OpenTelemetry para todo el servicio.

```go
shutdown, err := telemetry.InitTelemetry(ctx, telemetry.Config{
	ServiceName: "order-service",
	Environment: "production",
	Endpoint:    "collector.internal:4317",
	SampleRate:  0.1,
})
if err != nil {
	return err
}
defer shutdown(context.Background()) // envía los spans pendientes
```

Llámala una vez, al arrancar. Después usa `otel.Tracer("componente")` en cualquier paquete; `logger` agrega solo `trace_id` y `span_id`.

| Campo | Qué hace |
|---|---|
| `ServiceName`, `Environment` | Identifican el servicio en cada traza |
| `Endpoint` | Dirección OTLP gRPC del colector. Vacío: no exporta, útil en local |
| `Insecure` | Sin TLS, para un colector local |
| `SampleRate` | Parte de las trazas que se guarda, de 0 a 1. `0` equivale a 1: todas |
| `ExporterOptions` | Opciones extra del exportador, como cabeceras de autenticación. Requiere `Endpoint` |

```go
ExporterOptions: []otlptracegrpc.Option{
	otlptracegrpc.WithHeaders(map[string]string{"api-key": key}),
}
```

**La decisión de quien llama manda.** Si una petición llega con una traza descartada, este servicio tampoco la guarda, sin importar su `SampleRate`. `SampleRate` solo decide en las trazas que empiezan aquí.
