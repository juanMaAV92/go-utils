# go-utils

[![CI](https://github.com/juanMaAV92/go-utils/actions/workflows/ci.yml/badge.svg)](https://github.com/juanMaAV92/go-utils/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/juanMaAV92/go-utils?color=6ee7a8&label=release)](https://github.com/juanMaAV92/go-utils/releases)
[![Go Reference](https://pkg.go.dev/badge/github.com/juanMaAV92/go-utils.svg)](https://pkg.go.dev/github.com/juanMaAV92/go-utils)
![Go](https://img.shields.io/badge/Go-1.26-00ADD8?logo=go&logoColor=white)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![Docs](https://img.shields.io/badge/docs-juanmaav92.github.io-6ee7a8)](https://juanmaav92.github.io/go-utils)

Librería de utilidades en Go para construir microservicios en AWS. Módulo único, patrones consistentes en todos los paquetes: `ConfigFromEnv`, errores que se pueden distinguir y trazabilidad distribuida con OpenTelemetry.

> Documentación interactiva: **https://juanmaav92.github.io/go-utils**
>
> Ejemplo real: [go-echo-blueprint](https://github.com/juanMaAV92/go-echo-blueprint) — template de microservicio Echo con arquitectura por capas que integra base de datos (PostgreSQL), caché (Redis), mensajería (SQS/SNS), tracing distribuido, validación y middleware de identidad.

```bash
go get github.com/juanMaAV92/go-utils
```

```go
import "github.com/juanMaAV92/go-utils/logger"
```

Requiere Go 1.26+.

---

## v0.8 (en desarrollo)

> La 0.8 todavía no tiene tag: `go get` instala la última versión publicada, no lo que describe esta rama. La API puede cambiar hasta que salga.

El módulo se importa sin sufijo: `github.com/juanMaAV92/go-utils`, no `.../go-utils/v2`. Lo que cambia:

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
- **errors** — `WithCause` conserva el error original para los logs sin mostrarlo al cliente.
- **telemetry** — el muestreo siempre respeta la decisión del servicio que llama.
- **pointers** — se retiró `Pointer`: Go 1.26 permite `new(valor)`.

### Pasar de la 2.0.1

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
| `httpclient.Response.Headers["X"]` | `Headers.Get("X")`: es un `http.Header` |
| `httpclient.WithRetryCount` reintentaba todo | `POST` y `PATCH` necesitan `WithRetrySafe()` |
| El error de `httpclient` traía el cuerpo de la respuesta | Ya no, para no filtrar datos. Está en `StatusError.Body` |
| `httpclient` guardaba las cookies | Solo con `WithCookieJar(jar)` |
| Respuestas sin límite en `httpclient` | 64 MiB; se cambia con `WithMaxResponseBytes` |

---

## Paquetes

### Core

| Paquete | Descripción |
|---|---|
| [`env`](env/) | Parseo de variables de entorno con conversión de tipos y valores seguros por defecto |
| [`errors`](errors/) | Respuestas estructuradas de error HTTP |
| [`logger`](logger/) | Logger estructurado basado en `log/slog` con inyección automática de trazas/spans de OTel |
| [`redact`](redact/) | Oculta credenciales en textos, structs y cuerpos JSON |
| [`retry`](retry/) | Reintentos con espera creciente, variación aleatoria y respeto del contexto |
| [`saga`](saga/) | Pasos con compensación en orden inverso cuando algo falla |
| [`pagination`](pagination/) | Paginación por página o por cursor, con límites y respuesta genérica |
| [`telemetry`](telemetry/) | Inicialización del SDK de OpenTelemetry (exportador OTLP, sampler y recurso base) |
| [`validator`](validator/) | Wrapper de `go-playground/validator` que retorna respuestas estructuradas de error |
| [`pointers`](pointers/) | Helpers genéricos para punteros (`Value[T]`, `FirstNonNil`) |
| [`timeutil`](timeutil/) | Utilidades para fechas: tipo `Date` (`AAAA-MM-DD`), formateo y conversión a punteros |
| [`httpclient`](httpclient/) | Cliente HTTP con JSON tipado, reintentos seguros, trazas y logs sin credenciales |
| [`soap`](soap/) | Cliente SOAP 1.1 con faults y adjuntos MTOM |
| [`jwt`](jwt/) | Firma y validación de tokens RS256 con claims propios y rotación de llaves |

### Infraestructura

| Paquete | Descripción |
|---|---|
| [`postgres`](postgres/) | SQL explícito con tipos, transacciones entre repositorios, filtros, paginación y migraciones. [`pgtest`](postgres/pgtest/) da una base por prueba |
| [`redis`](redis/) | Caché con lecturas tipadas, grupos, conjuntos, Pub/Sub y [límite de peticiones](redis/ratelimit/). [`redistest`](redis/redistest/) da llaves propias por prueba |
| [`sessions`](sessions/) | Sesiones de usuario en Redis: crear, renovar, listar y cerrar una o todas |
| [`s3`](s3/) | Objetos en S3: guardar, leer, copiar, borrar y firmar URLs |

### Mensajería

| Paquete | Descripción |
|---|---|
| [`sqs`](sqs/) | Productor por lotes y consumidor que renueva, borra por lotes, respeta FIFO y se apaga sin perder trabajo |
| [`sns`](sns/) | Productor con la traza en los atributos |
| [`scheduler`](scheduler/) | Ejecuciones únicas de una Lambda con EventBridge Scheduler |

### Servidor y pruebas

| Paquete | Descripción |
|---|---|
| [`web`](web/) | Servidor HTTP sobre `net/http`: rutas, errores, middlewares, lectura de cuerpo y query, salud y apagado ordenado |
| [`web/echoadapter`](web/echoadapter/) | Errores de esta librería en Echo. Es el único paquete que importa Echo, con [`echotest`](web/echoadapter/echotest/) para las pruebas |
| [`identity`](identity/) | Identidad del usuario desde las cabeceras del gateway, con permisos y roles |
| [`testutil`](testutil/) | Ayudas para probar cualquier `http.Handler` (`AssertStatus`, `AssertJSONField`, `DecodeJSON`) |

---

## Diseño

- **Observabilidad nativa** — cada paquete emite spans de OpenTelemetry; el logger inyecta `trace_id`/`span_id` automáticamente desde el contexto.
- **ConfigFromEnv(prefix)** — patrón consistente en todos los paquetes de AWS; el prefijo aísla las variables de entorno por instancia del cliente.
- **Tipos concretos** — cada paquete devuelve un struct; tu código define la interfaz con los pocos métodos que usa, y así es fácil de probar.
- **Sin credenciales fijas** — todos los paquetes de AWS usan la cadena de credenciales estándar (variables de entorno, archivo config, IAM roles).

---

## Licencia

MIT
