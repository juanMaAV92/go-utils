# retry

Repite una operación que falló por un motivo pasajero.

```go
user, err := retry.Do(ctx, retry.Policy{}, func(ctx context.Context) (User, error) {
	return users.Get(ctx, id)
})
```

> Úsalo solo si repetir la operación no la duplica: lecturas, o escrituras con llave de idempotencia. Un timeout no garantiza que la operación no se haya aplicado.

| Campo de `Policy` | Por defecto |
|---|---|
| `Attempts`: total, incluido el primero | 3 |
| `BaseDelay`: espera antes del primer reintento | 100 ms |
| `Factor`: cuánto crece cada espera | 2 |
| `MaxDelay` | 10 s |
| `Retryable`: qué errores se reintentan | `retry.IsTransient` |

- Cada espera es aleatoria, entre la mitad y el total de lo calculado, para que muchos clientes no reintenten a la vez.
- Se detiene si el contexto termina. Si la espera no cabe en su plazo, devuelve el error de inmediato.
- Devuelve el último error sin modificarlo. Si el contexto se cancela durante una espera, el error incluye ambos.

## Qué se considera pasajero

`IsTransient` acepta timeouts de red, conexiones rechazadas o cortadas y respuestas incompletas. Una cancelación, nunca.

Un error propio puede decidirlo con un método:

```go
func (e *StatusError) Retryable() bool { return retry.IsTransientStatus(e.Code) }
```

Con `RetryAfter() time.Duration`, el error fija la espera mínima, como la cabecera `Retry-After`. Si pide más que `MaxDelay`, `Do` devuelve el error sin esperar.

`IsTransientStatus` acepta 408, 429, 502, 503 y 504.
