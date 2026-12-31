# web

Servicios HTTP sobre `net/http`, sin framework: handlers que devuelven un error, un solo lugar que lo convierte en respuesta, middlewares y apagado ordenado.

```go
mux := web.NewMux(log)
mux.Use(web.RequestID(), web.AccessLog(log), web.Recover(log))

mux.Handle("GET /users/{id}", func(w http.ResponseWriter, r *http.Request) error {
	user, err := users.Find(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	return web.JSON(w, http.StatusOK, user)
})

srv := web.NewServer(":8080", mux, log)
srv.OnClose("db", db.Close) // cualquier func(ctx) error, como la de postgres
err := srv.Run(ctx) // hasta SIGINT o SIGTERM
```

Hay un servicio completo en [`example_test.go`](example_test.go).

## Errores

| El handler devuelve | Respuesta | Log |
|---|---|---|
| `*errors.ErrorResponse`, solo o envuelto | La suya | Si es 5xx, con su causa, o si la respuesta ya había empezado |
| Un cuerpo más grande que el límite | 413 | — |
| Cualquier otro error, o un `panic` con `Recover` | 500 con un texto genérico | Causa completa, ruta e id de petición |
| Un error después de empezar a responder | Lo que ya se envió | Igual que arriba |

- La causa nunca llega al cliente, y las credenciales que contenga se ocultan en el log.
- Un 503 o un 504 se registra como `Warning`: es exceso de carga o el fallo de otro servicio, no un error de este.
- Si el cliente cerró la conexión, el fallo también es un `Warning` y el log de acceso muestra 499.
- `Mux` también responde en JSON los 404 y 405.

## Leer la petición

```go
in, err := web.Bind[NewUser](r) // JSON y validación: 400, 413 o 415
id, err := web.PathUUID(r, "id")

q := web.Query(r)
active, from, ids := q.Bool("active"), q.Date("from"), q.UUIDs("ids", 50)
if err := q.Err(); err != nil { // todos los problemas en un solo 400
	return err
}
```

`Bind` lee hasta 1 MiB. `web.BodyLimit(n)` lo cambia para todo el servicio o para una ruta; manda el más interno.

## Middlewares

Orden recomendado, del más externo al más interno:

| Middleware | Hace |
|---|---|
| `Trace()` | Abre un span con el nombre de la ruta y continúa la traza de quien llama. Devuelve su id en `X-Trace-Id` |
| `RequestID()` | Conserva o crea `X-Request-ID` |
| `RealIP(proxies)` | Busca la IP del cliente detrás de los proxies declarados |
| `AccessLog(log)` | Una línea `http.server` por petición, con la query sin credenciales: `error` si es un 5xx, `warn` si es 503 o 504 |
| `Recover(log)` | Convierte un `panic` en 500 |
| `SecurityHeaders(cfg)` | `nosniff`, `X-Frame-Options`, CSP y, si se pide, HSTS |
| `CORS(cfg)` | Permite llamadas desde otras páginas |

Por ruta: `CacheControl`, `BodyLimit`, `RateLimit` e `InternalKey`.

- **`RealIP`:** `X-Forwarded-For` lo puede escribir cualquiera. Declara solo las redes de tus proxies; sin ellas se usa la IP de la conexión.
- **`RateLimit`:** `NewMemoryLimiter` cuenta por proceso. Con varias instancias, el límite real se multiplica. Para compartirlo entre todas está `ratelimit.New`, en `redis/ratelimit`. Si el limitador falla, la petición pasa.
- **`InternalKey`:** acepta varias llaves a la vez, para cambiarlas sin cortes.

## Servidor

Al recibir `SIGTERM`: `Ready` pasa a 503, espera `WithDrainDelay`, deja terminar las peticiones en curso (20 s) y cierra los recursos en orden inverso (10 s en total, y hasta 1 s más por cada recurso que falte cuando se agotan). Una segunda señal termina el proceso de inmediato; por eso, desde que empieza el apagado, un manejador propio de `SIGINT` o `SIGTERM` deja de recibirlas.

Los tiempos límite tienen valores por defecto. `WithWriteTimeout`, 60 s, también corta descargas largas: súbelo si envías archivos grandes.

`Live` solo dice que el proceso responde. Las dependencias van en `Ready`: reiniciar el servicio no arregla una base caída.

Cada comprobación tiene 2 s y una sola ejecución a la vez, que comparten las peticiones que coinciden. Si una ignora su contexto y se queda colgada, `Ready` responde 503 hasta que esa ejecución termine: usa siempre el `ctx` que recibe.

## WebSockets

`w` cumple `http.Hijacker`, así que las librerías de WebSocket funcionan dentro de un `Handler`. En los logs y trazas la petición queda con estado 101. Como en `net/http`, el apagado no espera ni cierra esas conexiones: ciérralas tú.
