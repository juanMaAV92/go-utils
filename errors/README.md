# errors

Errores HTTP con código y mensajes, listos para responder como JSON. El núcleo no depende de ningún framework; la integración con Echo está en [`web/echoadapter`](../web/echoadapter/).

```go
import apperrors "github.com/juanMaAV92/go-utils/errors"

return apperrors.ErrNotFound()
return apperrors.ErrConflict("el email ya existe")
return apperrors.ErrBadRequest().WithMessages([]string{"falta email", "falta nombre"})
return apperrors.New(http.StatusTeapot, "IM_A_TEAPOT", []string{"short and stout"})
```

```json
{ "code": "CONFLICT", "messages": ["el email ya existe"] }
```

## Guardar la causa

```go
if err != nil {
	return apperrors.ErrInternalServer().WithCause(err)
}
```

La causa aparece en `Error()`, para el log, y se puede buscar con `errors.Is` y `errors.As`. **Nunca sale en el JSON**, así que el cliente no la ve.

## Datos para el cliente

```go
return apperrors.New(409, "USER_VERSION_CONFLICT", []string{"changed by someone else"}).
	WithDetails(map[string]any{"current_version": 3})
```

`details` solo sale en el JSON si tiene algo. Es público: no pongas ahí lo que respondió otro servicio.

No pongas `err.Error()` como mensaje: los mensajes sí llegan al cliente.

## Constructores

| Función | HTTP | `code` |
|---|---|---|
| `ErrBadRequest` | 400 | `BAD_REQUEST` |
| `ErrUnauthorized` | 401 | `UNAUTHORIZED` |
| `ErrForbidden` | 403 | `FORBIDDEN` |
| `ErrNotFound` | 404 | `NOT_FOUND` |
| `ErrMethodNotAllowed` | 405 | `METHOD_NOT_ALLOWED` |
| `ErrRequestTimeout` | 408 | `REQUEST_TIMEOUT` |
| `ErrConflict` | 409 | `CONFLICT` |
| `ErrRequestEntityTooLarge` | 413 | `REQUEST_ENTITY_TOO_LARGE` |
| `ErrUnsupportedMediaType` | 415 | `UNSUPPORTED_MEDIA_TYPE` |
| `ErrUnprocessable` | 422 | `UNPROCESSABLE_ENTITY` |
| `ErrTooManyRequests` | 429 | `TOO_MANY_REQUESTS` |
| `ErrInternalServer` | 500 | `INTERNAL_ERROR` |
| `ErrBadGateway` | 502 | `BAD_GATEWAY` |
| `ErrServiceUnavailable` | 503 | `SERVICE_UNAVAILABLE` |
| `ErrGatewayTimeout` | 504 | `GATEWAY_TIMEOUT` |

Cada llamada devuelve un error nuevo. `WithMessage`, `WithMessages`, `WithDetails` y `WithCause` devuelven una copia y no cambian el original.

`FromStatus(estado)` devuelve el error predefinido de un estado HTTP.

## Responder

`web.Mux` y `web.WriteError` responden con este JSON y registran la causa de un 5xx. Con Echo:

```go
e.HTTPErrorHandler = echoadapter.HTTPErrorHandler(log)
```
