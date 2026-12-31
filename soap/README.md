# soap

Cliente SOAP 1.1 con faults, adjuntos MTOM y errores que dicen si la operación pudo haberse ejecutado.

```go
type GetUser struct {
    XMLName xml.Name `xml:"urn:users GetUser"`
    ID      string   `xml:"id"`
}
type GetUserResponse struct {
    XMLName xml.Name `xml:"urn:users GetUserResponse"`
    Name    string   `xml:"name"`
}

users := soap.NewClient(httpclient.New(log, httpclient.WithServiceName("users")), log, "https://example.com/users")

var out GetUserResponse
resp, err := users.Call(ctx, "urn:users/GetUser", GetUser{ID: "1"}, &out)
```

Los adjuntos quedan en `resp.Attachments`, por su `Content-ID` sin los signos `< >`. El límite de la respuesta es de 64 MiB y se cambia con `soap.WithMaxResponseBytes`.

## Errores

| Error | Significa | ¿Pudo ejecutarse? |
|---|---|---|
| `*Fault` | El servicio respondió un fault, con cualquier estado HTTP | Depende del código |
| `*TransportError` con `Sent=false` | No hubo conexión con el servidor | **No.** Puedes repetirla |
| `*TransportError` con `Sent=true` | Se envió y no hubo respuesta completa | Sí |
| `*HTTPError` | Estado distinto de 2xx, sin fault | Sí |
| `*DecodeError` | Respuesta 2xx que no se pudo leer | Sí |

```go
if e, ok := errors.AsType[*soap.TransportError](err); ok && !e.Sent {
    // repetir es seguro
}
```

El cliente nunca repite una llamada por su cuenta, aunque `httpclient` tenga reintentos.

El texto de los errores no incluye lo que respondió el servidor, que puede traer datos personales. Está en `Fault.String` y `Fault.Detail` (el XML dentro de `<detail>`), o en la causa de `DecodeError`.

Se leen respuestas en UTF-8, ASCII e ISO-8859-1. Otra codificación es `*DecodeError`.
