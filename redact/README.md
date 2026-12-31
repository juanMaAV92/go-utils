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

## Seguir un id sin mostrarlo

`redact.Fingerprint(sessionID)` devuelve 12 caracteres, siempre los mismos para el mismo id. Úsalo solo con ids aleatorios: la huella de un correo o un documento se puede revertir probando valores.

## Qué oculta

- El valor de un campo **por su nombre**. No distingue mayúsculas, `_` ni `-`: `access_token`, `accessToken` y `Access-Token` son el mismo. También reconoce `db.password` y `user[password]`, y los nombres por defecto al final de uno más largo: `DB_PASSWORD`, `stripeApiKey`, `X-Auth-Token`.
- Por defecto: contraseñas, tokens, secretos, llaves de API y privadas, cookies, `Authorization`, ids de sesión y firmas de AWS. La lista completa está en `redact.DefaultKeys()`.
- En `URL` y `Query`, también `code`, `key`, `sig` y `signature`: el código de un inicio de sesión o la firma de un enlace. Solo con ese nombre exacto (`country_code` se ve) y solo ahí, porque en un cuerpo `code` suele ser el código de un error.
- Los pares sin comillas `llave=valor` y `llave: valor`: cabeceras HTTP, YAML y la salida de `%+v`.
- La contraseña de `esquema://usuario:clave@host`.

| Método | Si no se puede analizar |
|---|---|
| `String` | Oculta los pares que reconoce, incluso en JSON cortado, y deja igual el resto |
| `Body` | Si menciona un nombre sensible, oculta **todo** el cuerpo |
| `Value` | Si no se puede convertir a JSON, devuelve `[FILTERED]` |

## Qué no oculta

- Una credencial suelta en una frase: `el token abc123 venció`. No hay un nombre de campo que la delate.
- Datos personales, como el email o el documento. Agrégalos en `New`.
- `llave: valor` dentro de una frase, porque es igual a un mensaje de error: `invalid token: expired` y `password: must have 8 characters` quedan intactos, y `falló con password: abc` también. Las cabeceras, como `Authorization:` o `X-Api-Key:`, sí se ocultan dentro de una frase.
- Un nombre con la palabra sensible al comienzo o en medio: `token_count` no se oculta.
- Un nombre tuyo al final de otro: `New("email")` no oculta `user_email`. Agrega los dos.
- Listas del tipo `{"name":"password","value":"abc"}`.

Ante la duda oculta de más: con comillas sin cerrar puede tapar también el texto que sigue.
