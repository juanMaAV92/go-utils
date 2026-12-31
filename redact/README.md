# redact

Oculta credenciales antes de que lleguen a un log o a una traza. Lo usa `logger` en cada línea.

```go
r := redact.New("email", "document_number") // las llaves por defecto más las tuyas

r.String(`login password=abc user=ana`) // login password=[FILTERED] user=ana
r.Body(body)                            // cuerpo HTTP
r.URL("https://h/p?token=abc&q=1")      // https://h/p?token=[FILTERED]&q=1
r.Header(req.Header)                    // copia
r.Query(req.URL.Query())                // copia
r.Error(err)                            // texto del error
r.Value(v)                              // struct, mapa, slice…
```

Un `Redactor` no cambia después de creado: crea uno y compártelo entre goroutines. Ningún método modifica lo que recibe.

## Qué oculta

- El valor de un campo **por su nombre**. No distingue mayúsculas, `_` ni `-`: `access_token`, `accessToken` y `Access-Token` son el mismo. También reconoce `db.password` y `user[password]`.
- Por defecto: contraseñas, tokens, secretos, llaves de API y privadas, cookies, `Authorization`, ids de sesión y firmas de AWS. La lista completa está en `redact.DefaultKeys()`.
- La contraseña de `esquema://usuario:clave@host`.

| Método | Si no se puede analizar |
|---|---|
| `String` | Oculta los pares que reconoce, incluso en JSON cortado, y deja igual el resto |
| `Body` | Si menciona un nombre sensible, oculta **todo** el cuerpo |
| `Value` | Si no se puede convertir a JSON, devuelve `[FILTERED]` |

## Qué no oculta

- Una credencial suelta en una frase: `el token abc123 venció`. No hay un nombre de campo que la delate.
- Datos personales, como el email o el documento. Agrégalos en `New`.
- Un nombre que solo contiene una palabra sensible: `token_count` no se oculta.
- Listas del tipo `{"name":"password","value":"abc"}`.

Ante la duda oculta de más: con comillas sin cerrar puede tapar también el texto que sigue.
