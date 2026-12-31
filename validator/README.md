# validator

Valida structs con [go-playground/validator](https://github.com/go-playground/validator) y devuelve errores del paquete `errors`.

```go
v := validator.New() // siempre la misma instancia

err := v.Validate(req)            // struct, slice o array
err := v.BindAndValidate(c, &req) // c: cualquier tipo con Bind(any) error
```

| Resultado | HTTP | `code` |
|---|---|---|
| Campos inválidos: los informa todos, con su nombre en JSON | 400 | `VALIDATION_FAILED` |
| No se pudo leer el cuerpo; el error original queda como causa | 400 | `INVALID_REQUEST_BODY` |
| El dato no se puede validar (puntero nulo, no es un struct); el error original queda como causa | 500 | `INTERNAL_ERROR` |

```json
{
  "code": "VALIDATION_FAILED",
  "messages": ["email is required", "username must be at least 3 characters"]
}
```

En un slice, el mensaje indica la posición: `[1].name is required`. `*Validator` sirve directamente como `e.Validator` en Echo.

## Mensajes

| Tag | Mensaje |
|---|---|
| `required` | `{campo} is required` |
| `email`, `url`, `uuid`, `datetime` | `{campo} must be a valid …` |
| `min`, `max`, `len` | `{campo} must be at least / at most / exactly {n}`, más `characters` en textos o `items` en listas |
| `gt`, `gte`, `lt`, `lte` | `{campo} must be greater than / less than …` |
| `oneof` | `{campo} must be one of: {valores}` |
| `numeric`, `alpha`, `alphanum` | mensaje de formato |
| `required_if`, `required_unless`, `required_with`, `required_without` | mensaje condicional |
| otro | `{campo} is invalid ({tag})` |
