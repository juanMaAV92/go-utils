# identity

Lleva la identidad del usuario desde las cabeceras que pone un gateway hasta los handlers y el siguiente servicio.

> **Estas cabeceras las puede escribir cualquiera.** Usa este paquete solo detrás de un gateway que valide al usuario y **reemplace** las que mande el cliente. Un servicio expuesto directamente no debe confiar en ellas.

```go
mux.Use(identity.Middleware(identity.HeaderConfig{Extra: []string{"X-Tenant-ID"}}))
mux.Handle("DELETE /users/{id}", deleteUser, identity.RequireCapability("users:delete"))
```

`Middleware` responde 401 si falta el código de usuario, y `RequireCapability` responde 403 si falta el permiso. Si algunas rutas son públicas, como las de salud, pasa `Middleware` por ruta y no con `Use`.

| Campo | Cabecera por defecto | |
|---|---|---|
| `UserCode` | `X-User-Code` | Obligatoria |
| `Email` | `X-User-Email` | |
| `Roles` | `X-User-Roles` | Separados por comas |
| `Permissions` | `X-User-Permissions` | Separados por comas |
| `Extra` | — | Otras cabeceras; quedan en `Identity.Attributes` |

## Leer la identidad

```go
id, ok := identity.FromContext(ctx)
identity.GetUserCode(ctx) // también GetEmail, GetRoles y GetPermissions
identity.GetAttribute(ctx, "X-Tenant-ID")

identity.HasPermission(ctx, "orders:create")
identity.HasAnyPermission(ctx, "orders:create", "orders:manage")
identity.HasRole(ctx, "admin", "manager")
identity.FilterPermissions(ctx, "orders:*") // solo los que coinciden
```

El permiso `all:all` pasa cualquier `HasPermission`. `FilterPermissions` no lo agrega: si acotas los permisos, no debe colarse el que los tiene todos.

## Pasarla a otro servicio

```go
client.Post(ctx, "/reservations", body, identity.ToRequestOptions(ctx)...)
client.Post(ctx, "/reservations", body, identity.ToRequestOptions(ctx, "inventory:*")...) // solo esos permisos
```

Reenvía las mismas cabeceras que llegaron. Las vacías no se envían.

## Con Echo

```go
e.Use(echo.WrapMiddleware(identity.Middleware(identity.HeaderConfig{})))
```

## En pruebas

```go
ctx := identity.WithIdentity(t.Context(), &identity.Identity{UserCode: "u1", Permissions: []string{"orders:create"}})
```
