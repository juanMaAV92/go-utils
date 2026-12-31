# timeutil

Fechas que pueden ser `nil`, y límites del día.

| Función | Resultado |
|---|---|
| `ParseDate("2026-12-31")`, `ParseDateTime("2026-12-31T10:30:00Z")` | `*time.Time`; un texto vacío da `nil` sin error |
| `FormatDate(t)`, `FormatDateTime(t)` | El texto, o `""` si `t` es `nil` |
| `TimeValue(t)` | La fecha, o la fecha cero si `t` es `nil` |
| `TimePtr(t)` | Un puntero a `t` |
| `IsZeroOrNil(t)` | Si es `nil` o la fecha cero |
| `After(t, u)`, `Before(t, u)` | Como los de `time`; `false` si `t` es `nil` |
| `StartOfDay(t)`, `EndOfDay(t)` | 00:00:00 y 23:59:59.999999999 en la zona horaria de `t` |

`DateLayout` y `DateTimeLayout` son los formatos que usan estas funciones.

Para consultar un día completo en la base, prefiere `>= StartOfDay(t)` y `< StartOfDay(t.AddDate(0, 0, 1))`: Postgres guarda microsegundos y redondea el final del día.
