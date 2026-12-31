# saga

Deshace los cambios hechos en **otros servicios** cuando un paso posterior falla.

```go
err := saga.Run(ctx, "link-account", log, func(s *saga.Saga) error {
	key := uuid.NewString() // identifica este intento en el otro servicio
	acc, err := saga.Do(s, "create-account",
		func(ctx context.Context) (Account, error) { return accounts.Create(ctx, key, user) },
		func(ctx context.Context, _ Account, _ error) error { return accounts.DeleteByKey(ctx, key) },
	)
	if err != nil {
		return err
	}
	return users.SetAccount(s.Context(), user.ID, acc.ID)
})
```

Si falla `SetAccount`, se borra la cuenta creada.

## Cuándo usarla

| Necesidad | Usa |
|---|---|
| Todos los cambios están en tu base | Una transacción |
| Cambias otro servicio y también tu base | `saga` |
| Algo que debe ocurrir sí o sí después | Outbox |

> **Vive en memoria.** Si el proceso muere a la mitad, no se deshace nada.

## Reglas

- Deshace en orden inverso si la función devuelve un error o hace `panic`. El `panic` sigue su curso después.
- **También deshace el paso que falló**, con `stepErr` distinto de `nil`: una llamada con timeout pudo haberse aplicado. El `undo` debe aceptar que no haya nada que borrar.
- Si sabes que el paso no cambió nada, como en un 409, devuelve `saga.NotApplied(err)` y no se deshará. Sin eso podrías borrar algo que ya existía.
- Borra por la llave del intento, no por el id del usuario ni por su email.
- Cada `undo` corre aunque el contexto original se haya cancelado, y tiene 10 s; se cambia con `saga.WithUndoTimeout`. Debe respetar el contexto que recibe.
- Si un `undo` falla, los demás continúan. Su error se une al original y queda en el log.
- Si la función devuelve `nil` no se deshace nada, aunque haya ignorado el error de un paso.
- Un paso sin nada que deshacer lleva `nil` como `undo`.

`Do` se puede llamar desde varias goroutines, pero hay que esperarlas antes de volver. Cada paso y cada `undo` tienen su span.
