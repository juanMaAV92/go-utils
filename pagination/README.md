# pagination

Lee los parámetros de paginación de la URL y arma la respuesta. No depende de ningún framework.

| | Por página | Por cursor |
|---|---|---|
| Útil para | Tablas con número de página | Listas largas o que cambian seguido |
| Total de registros | Sí | No |
| Costo de avanzar | Crece con la página | Siempre igual |
| Si se insertan filas mientras se navega | Puede repetir o saltar | No |

## Por página

```go
p, err := pagination.FromQuery(r.URL.Query()) // ?page=2&limit=50
if err != nil {
	return err // 400 VALIDATION_FAILED
}
rows, total, err := users.List(ctx, p.Limit, p.Offset())
return web.JSON(w, 200, pagination.NewPage(rows, total, p))
```

```json
{ "data": [], "meta": { "total": 41, "page": 2, "limit": 20, "last_page": 3 } }
```

## Por cursor

El cursor es la llave de orden de la última fila entregada. Debe identificar una sola fila: agrega el id si ordenas por fecha.

```go
type userKey struct {
	At time.Time `json:"at"`
	ID string    `json:"id"`
}

p, err := pagination.CursorFromQuery(r.URL.Query()) // ?cursor=...&limit=20
var after userKey
if p.Cursor != "" {
	after, err = pagination.DecodeCursor[userKey](p.Cursor)
}
rows, err := users.After(ctx, after, p.Limit+1) // una fila de más: indica si hay otra página
page, err := pagination.NewCursorPage(rows, p.Limit, func(u User) userKey { return userKey{u.CreatedAt, u.ID} })
```

```json
{ "data": [], "meta": { "limit": 20, "next_cursor": "eyJhdCI6..." } }
```

En la última página no hay `next_cursor`.

> El cursor no es secreto ni está firmado: el cliente puede leerlo y cambiarlo. No guardes en él datos privados ni lo uses para decidir permisos.

## Opciones

| Opción | Por defecto |
|---|---|
| `WithLimits(porDefecto, máximo)` | 20 y 200 |
| `WithLimitAlias("size")`: otro nombre para `limit`; si llegan ambos, manda `limit` | ninguno |

Un valor fuera de rango es un error 400; no se ajusta en silencio.
