# echoadapter

Para usar esta librería con [Echo](https://echo.labstack.com/). Es el único paquete que lo importa, junto con [`echotest`](echotest/).

```go
e := echo.New()
e.HTTPErrorHandler = echoadapter.HTTPErrorHandler(log)
```

Todo error sale con el mismo JSON de [`errors`](../../errors/), venga de `errors` o de Echo. Un 5xx deja una línea en el log con su causa, incluida la de `echo.HTTPError.Internal`; el cliente no la ve.

## Middlewares

Echo es un `http.Handler`, así que los middlewares de `web` lo envuelven completo:

```go
handler := web.Trace()(web.AccessLog(log)(web.Recover(log)(e)))
```

Úsalos así y no con `e.Use`: Echo escribe la respuesta de un error después de sus middlewares, y el log mostraría otro estado. La ruta de Echo, como `/users/:id`, no se registra; solo la dirección.

Los que no miran la respuesta, como `identity`, también sirven dentro de Echo:

```go
e.Use(echo.WrapMiddleware(identity.Middleware(identity.HeaderConfig{})))
```
