# httpclient

Cliente HTTP sobre `net/http` con tiempo límite, reintentos seguros, trazas y logs sin credenciales.

```go
payments := httpclient.New(log,
    httpclient.WithBaseURL("https://api.example.com"),
    httpclient.WithServiceName("payments"), // aparece en errores, logs y trazas
    httpclient.WithTimeout(5*time.Second),
    httpclient.WithRetryCount(2),
    httpclient.WithLogging(true),
)

user, err := httpclient.Call[User](ctx, payments, http.MethodGet, "/users/1", nil)
if err != nil {
    return httpclient.ToErrorResponse(err)
}
```

Crea un cliente por servicio al arrancar y compártelo: cada uno tiene sus propias conexiones.

## Hacer una petición

- `Call[T]` decodifica el JSON de la respuesta en `T`.
- `client.Get`, `Post`, `Put`, `Patch`, `Delete` y `Do` devuelven un `*Response` con `StatusCode`, `Headers`, `Body`, `JSON(&v)` y `String()`.

| Cuerpo | Se envía |
|---|---|
| `nil` | Sin cuerpo |
| `string`, `[]byte` | Tal cual |
| `io.Reader` | Tal cual, sin cargarlo en memoria. No se reintenta |
| Otro valor | Como JSON, o como XML si el `Content-Type` es XML |

Sin `Content-Type` propio se usa `application/json`. Con un cuerpo JSON o XML, `Accept` toma el mismo valor si no lo defines.

## Errores

| Error | Cuándo |
|---|---|
| `*StatusError` | La respuesta no es 2xx. Trae `StatusCode`, `Header` y `Body`; también recibes el `*Response` |
| `ErrResponseTooLarge` | El cuerpo pasa el límite |
| `context.Canceled`, `context.DeadlineExceeded` | Se canceló o venció el tiempo |
| Otro | La red. La causa se encuentra con `errors.Is` y `errors.As` |

El texto de un error nunca incluye el cuerpo de la respuesta ni la URL, que puede llevar un token.

`ToErrorResponse(err)` lo convierte en la respuesta para tu propio cliente. Deja pasar 400, 404, 409 y 422 con su `code` y `messages`; lo demás es 502, o 504 si el otro servicio no respondió a tiempo. Un 401 del otro servicio habla de **tus** credenciales, no de las del usuario. Para elegir otros estados: `ToErrorResponse(err, 404, 403)`.

## Reintentos

`WithRetryCount(n)` reintenta fallos de red y los estados 408, 429, 502, 503 y 504, con esperas crecientes. Respeta `Retry-After` si no pasa de 10 segundos.

`POST` y `PATCH` **no** se reintentan, porque se podría repetir la operación. Si el otro servicio ignora los repetidos, por ejemplo con una llave de idempotencia, agrega `WithRetrySafe()`.

## Opciones del cliente

| Opción | Por defecto | |
|---|---|---|
| `WithBaseURL(url)` | — | Una URL absoluta en la petición la reemplaza y recibe las mismas cabeceras: no uses una que venga del usuario |
| `WithTimeout(d)` | 60 s | Por intento, incluida la lectura del cuerpo. 0 es sin límite |
| `WithRetryCount(n)` | 0 | |
| `WithServiceName(s)` | `upstream` | |
| `WithUserAgent(s)` | `go-http-client/1.0` | |
| `WithDefaultHeaders(m)` | — | |
| `WithLogging(true)` | no | Una línea `http.client` por petición, sin cuerpos |
| `WithBodyLogging(true)` | no | Agrega a esa línea los primeros 4 KB de cada cuerpo |
| `WithSensitiveKeys(...)` | — | Oculta más nombres, además de los de `redact` |
| `WithMaxResponseBytes(n)` | 64 MiB | |
| `WithRawResponses()` | no | `WithRawResponse` en todas las peticiones |
| `WithTransport(rt)` | — | Proxy, certificado de cliente o pruebas |
| `WithCookieJar(jar)` | — | Sin ella no se guardan cookies: un cliente suele servir a muchos usuarios |

## Opciones de la petición

| Opción | |
|---|---|
| `WithHeader(k, v)`, `WithHeaders(m)` | Reemplazan las del cliente |
| `WithAuthToken(token)` | `Authorization: Bearer` |
| `WithQueryParam(k, v...)`, `WithQueryParams(m)`, `WithQueryValues(v)` | Se suman a los de la URL. `WithQueryParam("codes", "a", "b")` envía `codes=a&codes=b` |
| `WithFormData(m)` | Formulario; reemplaza el cuerpo |
| `WithRequestTimeout(d)` | Reemplaza `WithTimeout`, más largo o más corto. Para limitar todos los intentos juntos usa el contexto |
| `WithRetrySafe()` | Permite reintentar `POST` y `PATCH` |
| `WithRawResponse(max)` | Cuerpo sin tocar; `0` usa el límite del cliente |
| `WithRequestLogging(b)`, `WithRequestBodyLogging(b)` | Reemplazan la opción del cliente |

## Respuesta cruda

Para archivos, firmas o cualquier respuesta que debas conservar byte a byte. El cuerpo llega como lo envió el servidor, sin descomprimir, y nunca se registra.

```go
func download(w http.ResponseWriter, r *http.Request) error {
    resp, err := files.Get(r.Context(), "/files/"+url.PathEscape(r.PathValue("id")), httpclient.WithRawResponse(20<<20))
    if err != nil {
        return httpclient.ToErrorResponse(err)
    }
    for _, name := range []string{"Content-Type", "Content-Encoding", "Content-Disposition"} {
        if v := resp.Headers.Get(name); v != "" {
            w.Header().Set(name, v)
        }
    }
    _, err = w.Write(resp.Body)
    return err
}
```

## Seguridad

- Logs y trazas ocultan credenciales por nombre, en cabeceras, parámetros y cuerpos. Un dato personal, como un correo, solo se oculta si lo agregas con `WithSensitiveKeys`.
- Si el otro servicio redirige a otro dominio solo viajan cabeceras inofensivas, como `Accept` o `Range`. Con un 307 o 308 el cuerpo sí se envía al nuevo dominio, como en cualquier cliente HTTP.
- Cada intento es un span de tipo cliente y propaga `traceparent`.
