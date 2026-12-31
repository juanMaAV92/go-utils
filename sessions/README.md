# sessions

Sesiones de usuario en Redis: se abren, se renuevan, se listan y se cierran, una o todas, de forma atómica. Usa las conexiones de un [`redis.Cache`](../redis/).

```go
store, err := sessions.New(cache, sessions.WithMaxPerUser(5), sessions.WithLogger(log))

id, err := store.Create(ctx, user.ID, Data{Role: "admin"}) // id va en la cookie
session, err := sessions.Get[Data](ctx, store, id)         // ErrNotFound: responde 401
err = store.Touch(ctx, id)                                 // renueva la inactividad
err = store.Revoke(ctx, id)                                // cerrar sesión
```

| Opción | Por defecto |
|---|---|
| `WithIdleTimeout` | 30 min sin `Touch` |
| `WithMaxLifetime` | 12 h en total, aunque se use |
| `WithMaxPerUser` | Sin máximo. Al pasarse cierra la más antigua |
| `WithPrefix` | `sessions` |

`Get` no renueva la sesión: llama a `Touch` cuando la petición cuente como actividad.

## Todas las de un usuario

```go
list, err := sessions.List[Data](ctx, store, user.ID)      // la más nueva primero
err = store.RevokeListed(ctx, user.ID, list[0].PublicID)   // "cerrar en ese equipo"
n, err := store.RevokeAll(ctx, user.ID)                    // tras cambiar la contraseña
```

- `PublicID` se puede mostrar: sirve para cerrar la sesión, no para entrar.
- En `RevokeListed`, el usuario debe ser **el que hace la petición**, nunca uno que venga en ella. Con la sesión de otro responde `ErrNotFound`.
- Un inicio de sesión simultáneo a `RevokeAll` queda antes, y se cierra, o después, y sigue abierto.

## Qué tener en cuenta

- **El id es la credencial.** Son 256 bits al azar; Redis guarda solo su hash, así que no se puede recuperar. No lo escribas en logs: para eso está `PublicID`.
- **La cookie** va con `HttpOnly`, `Secure` y `SameSite`.
- **Redis sin memoria:** si expulsa el índice de un usuario, sus sesiones dejan de servir y debe entrar otra vez. Es a propósito: `RevokeAll` no podría cerrarlas. Con `maxmemory-policy noeviction`, o un Redis aparte de la caché, no pasa.
- **Errores:** el paquete no los registra; hazlo tú, o devuélvelos desde un `web.Handler`. Con `redis.ErrMaybeApplied`, `RevokeAll` y `RevokeListed` pudieron haberse aplicado: repetirlos es seguro.
- Necesita Redis 6.2 o superior, de un solo nodo (sin Cluster).
- Los datos se guardan como JSON al crear la sesión y no se actualizan. Si cambian los permisos, cierra las sesiones con `RevokeAll`.
