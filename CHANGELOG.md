# Cambios

## 0.8.0 (sin publicar)

Rediseño completo: menos dependencias, SQL explícito, `net/http` en lugar de un framework y errores que se pueden distinguir. Cada paquete trae solo lo que necesita: importar `env` o `logger` no agrega AWS, Postgres ni Redis a tu binario.

El módulo se importa sin sufijo: `github.com/juanMaAV92/go-utils`, no `.../go-utils/v2`.

- **web** (nuevo) — servidor sobre `net/http`, sin framework: handlers que devuelven `error`, middlewares, rutas de salud y apagado ordenado.
- **httpclient** — ahora sobre `net/http`, sin Resty. Reintenta solo lo que es seguro repetir, decodifica JSON con tipos y ningún error muestra la URL ni el cuerpo.
- **soap** (nuevo) — cliente SOAP 1.1 con faults, adjuntos MTOM y errores que dicen si la operación pudo haberse ejecutado.
- **postgres** (nuevo) — SQL explícito con resultados tipados sobre pgx, transacciones entre repositorios y migraciones. Reemplaza `database/postgresql` y saca GORM.
- **redis** — lecturas con tipos, `GetOrSet` que calcula una sola vez, invalidación por grupos y límite de peticiones entre instancias. Reemplaza `cache/redis`.
- **sessions** (nuevo) — sesiones de usuario con vencimiento por inactividad y total, y cierre de todas a la vez.
- **sqs** — un solo paquete con productor y consumidor. El consumidor renueva la reserva de cada mensaje mientras trabaja, borra por lotes, respeta el orden FIFO y sobrevive a un `panic`. Reemplaza `messaging/sqs`.
- **sns**, **scheduler**, **s3** y **jwt** — salen de `messaging/`, `storage/` y `security/`. Errores que se pueden distinguir, copia de objetos, URLs firmadas con sus cabeceras y rotación de llaves.
- **identity** — middleware estándar, para `web`, Echo o cualquier router.
- **redact** (nuevo) — oculta credenciales en textos, structs y cuerpos JSON. El `logger` lo aplica a cada línea.
- **retry**, **saga** y **pagination** (nuevos) — reintentos con espera creciente, pasos con compensación y paginación por página o por cursor.
- **env** — `Load[T]` llena un struct desde las variables de entorno y reporta todos los errores juntos.
- **errors** — cuerpo `code`, `messages` y `details` opcional. `WithCause` conserva el error original para los logs sin mostrarlo al cliente.
- **telemetry** — el muestreo siempre respeta la decisión del servicio que llama.
- **pointers** — se retiró `Pointer`: Go 1.26 permite `new(valor)`.

### Pasar de la 2.0.1

Cada paquete tiene su propia tabla con el detalle. En negrita, lo que puede cambiar el comportamiento sin que falle la compilación o el arranque.

| Antes | Ahora |
|---|---|
| `go-utils/v2/...` | `go-utils/...` |
| `middleware/identity` | `identity`. `Middleware` y `RequireCapability` son `func(http.Handler) http.Handler`; en Echo, `echo.WrapMiddleware(...)` |
| `testutil/http` | `testutil` |
| `testutil/echo` | `web/echoadapter/echotest` |
| `errors/echo`, `e.HTTPErrorHandler = echoerr.HTTPErrorHandler` | `web/echoadapter`, `e.HTTPErrorHandler = echoadapter.HTTPErrorHandler(log)` |
| `database/postgresql` | `postgres`. **Leer ya no esconde las filas con borrado lógico y `Delete` borra de verdad**: ver la [tabla de equivalencias](postgres/README.md#pasar-de-databasepostgresql-gorm) |
| `cache/redis` | `redis`: ver la [tabla de equivalencias](redis/README.md#pasar-de-cacheredis) |
| `messaging/sqs/...` | `sqs`. **`WAIT_TIME_SECONDS` pasa a `WAIT_TIME` y los tiempos llevan unidad (`30s`)**, y hace falta el permiso `sqs:ChangeMessageVisibility`: ver la [tabla](sqs/README.md#pasar-de-messagingsqs) |
| `messaging/sns/...` | `sns`: ver la [tabla](sns/README.md#pasar-de-messagingsns) |
| `messaging/scheduler` | `scheduler`: ver la [tabla](scheduler/README.md#pasar-de-messagingscheduler) |
| `storage/s3` | `s3`: ver la [tabla](s3/README.md#pasar-de-storages3) |
| `security/jwt` | `jwt`: ver la [tabla](jwt/README.md#pasar-de-securityjwt) |
| `env.GetEnv` hacía `panic` si faltaba la variable | Devuelve `""`. **Compila igual**: cambia a `MustGetEnv` o `Load`. Ver la [tabla](env/README.md#cambios-desde-la-v2) |
| Campo inválido: 422 `VALIDATION_ERROR` | **400 `VALIDATION_FAILED`** |
| Cuerpo ilegible: `INVALID_REQUEST` | **`INVALID_REQUEST_BODY`** |
| Logs con `level` `INFO` y hora local | **`info`, `warn`, `error`, `fatal`, `debug`; hora UTC con milisegundos, y campo `instance`**. Revisa tus alertas |
| `httpclient`: `httpclient.request`, `status_code`, `response_time`, `downstream_service` | **`http.client`, `status`, `duration_ms`, `client`** |
| `pointers.Pointer(v)` | `new(v)` |
| `httpclient.Response.Headers["X"]` | `Headers.Get("X")`: es un `http.Header` |
| `httpclient.WithRetryCount` reintentaba todo | `POST` y `PATCH` necesitan `WithRetrySafe()` |
| El error de `httpclient` traía el cuerpo de la respuesta | Ya no, para no filtrar datos. Está en `StatusError.Body` |
| `httpclient` guardaba las cookies | Solo con `WithCookieJar(jar)` |
| Respuestas sin límite en `httpclient` | 64 MiB; se cambia con `WithMaxResponseBytes` |
