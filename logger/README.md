# logger

Log estructurado sobre `log/slog`.

```go
log := logger.New("order-service", "production")
log := logger.New("order-service", "local", logger.WithLevel(logger.DebugLevel))

log.Info(ctx, "order.create", "order created", "order_id", id, "user_id", uid)
log.Error(ctx, "payment.charge", "charge failed", "amount", 100, "error", err)
```

```json
{
  "time": "2026-12-31T10:30:00Z",
  "level": "INFO",
  "message": "order created",
  "service": "order-service",
  "step": "order.create",
  "order_id": "ord_123",
  "user_id": "usr_456",
  "trace_id": "4bf92f3577b34da6a3ce929d0e0e4736",
  "span_id": "00f067aa0ba902b7"
}
```

- `step` identifica la operación: `entidad.acción`.
- Los argumentos van en pares `"llave", valor`; también acepta `slog.Attr`. Uno sin llave sale como `!BADKEY`.
- Los campos quedan **planos**, en la raíz del JSON, para filtrarlos sin rutas.
- `trace_id` y `span_id` se agregan solos si hay un span activo en el contexto.
- Con el entorno `"local"` escribe texto legible; con cualquier otro, JSON.
- `Fatal` termina el proceso con código 1. Úsalo solo en el arranque.

## Credenciales

El mensaje y todos los campos pasan por [`redact`](../redact/README.md): contraseñas, tokens y llaves salen como `[FILTERED]`, también dentro de structs, mapas, URLs y errores.

```go
log := logger.New("order-service", "production", logger.WithSensitiveKeys("email", "document_number"))
```

`WithSensitiveKeys` suma nombres a los que ya se ocultan; los datos personales no están por defecto.

## Lo que no hace fallar un log

- Un error `nil` con tipo sale como `null`.
- Un valor que no se puede convertir a JSON, o cuyo método hace `panic`, sale como `[FILTERED]`.
- Con el nivel apagado no se convierte ni se revisa ningún argumento.

## Opciones

| Opción | Por defecto |
|---|---|
| `WithLevel(nivel)`: `FatalLevel`, `ErrorLevel`, `WarningLevel`, `InfoLevel`, `DebugLevel` | `InfoLevel` |
| `WithSensitiveKeys(nombres...)` | solo `redact.DefaultKeys()` |

No uses como campo propio `time`, `level`, `message`, `service`, `step`, `trace_id` ni `span_id`.
