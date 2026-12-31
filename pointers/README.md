# pointers

Ayudas para trabajar con punteros.

| Función | Resultado |
|---|---|
| `Value(p)` | El valor, o el cero de su tipo si `p` es `nil` |
| `FirstNonNil(a, b, c)` | El primer puntero que no es `nil`, o `nil` |
| `FirstNonNilOrEmptyString(a, b)` | El primero que no es `nil` ni apunta a `""`, o `nil` |
| `StringPtr(s)` | Un puntero a `s`, o `nil` si está vacío |
| `StringValue(p)` | El texto, o `""` si `p` es `nil` |

`Pointer(v)` ya no existe: desde Go 1.26 se escribe `new(v)`, por ejemplo `new(42)` o `new("hola")`.
