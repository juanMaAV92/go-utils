# env

Lee la configuración desde variables de entorno.

## Cargar un struct

```go
type Config struct {
	Port    int           `env:"PORT" default:"8080"`
	Host    string        `env:"HOST,required"`
	Timeout time.Duration `env:"TIMEOUT" default:"30s"`
	Origins []string      `env:"ORIGINS"` // separado por comas
	DB      DBConfig      `envPrefix:"DB"` // DB_HOST, DB_USER…
}

cfg, err := env.Load[Config]()
```

- Devuelve **todos** los errores juntos, no solo el primero.
- El error nombra la variable, pero nunca muestra su valor: podría ser una contraseña.
- Una variable en blanco cuenta como ausente.
- Un valor por defecto mal escrito falla siempre, aunque la variable esté definida.
- Si un campo tiene etiquetas `env` que `Load` no puede llenar, como las de un puntero a struct, devuelve un error en vez de ignorarlas.
- `env.WithPrefix("ORDERS")` antepone `ORDERS_` a todas, para tener varias bases, colas o cachés del mismo tipo.

Tipos: `string`, `bool`, enteros, flotantes, `time.Duration`, `[]string`, cualquier `encoding.TextUnmarshaler` y punteros a ellos. Un puntero queda en `nil` si la variable falta, lo que permite distinguir "ausente" de "cero".

## Leer una variable

| Función | Si falta | Si el valor es inválido |
|---|---|---|
| `GetEnv` | `""` | — |
| `GetEnvWithDefault`, `GetEnvAsSliceWithDefault` | valor por defecto | — |
| `GetEnvironment` | `"local"` | — |
| `MustGetEnv` | `panic` | — |
| `MustGetEnvAsIntWithDefault`, `MustGetEnvAsDurationWithDefault`, `MustGetEnvAsBoolWithDefault` | valor por defecto | `panic` |
| `MustHave(keys...)` | `panic` con todas las que faltan | — |

Las `Must…` son para el arranque, no para usarlas dentro de una petición.

## Cambios desde la v2

> **`GetEnv` ya no detiene el arranque.** Devuelve `""` si la variable falta. El código que dependía del `panic` compila igual, así que hay que cambiarlo a mano por `MustGetEnv` o `Load`.

| v2 | 0.8 |
|---|---|
| `GetEnv` | `MustGetEnv` |
| `GetEnvAsIntWithDefault` | `MustGetEnvAsIntWithDefault` |
| `GetEnvAsDurationWithDefault` | `MustGetEnvAsDurationWithDefault` |
| `GetEnvAsBoolWithDefault` | `MustGetEnvAsBoolWithDefault` |
