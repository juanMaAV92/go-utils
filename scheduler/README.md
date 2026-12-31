# scheduler

Ejecuta algo una vez, a una hora dada, con Amazon EventBridge Scheduler.

```go
cfg, err := scheduler.ConfigFromEnv("SCHEDULER") // SCHEDULER_REGION, SCHEDULER_ROLE_ARN, SCHEDULER_ENDPOINT
schedules, err := scheduler.New(ctx, cfg, log)

_, err = schedules.CreateSchedule(ctx, scheduler.ScheduleConfig{
	Name:         "reminder-" + id,
	ScheduleTime: time.Now().Add(24 * time.Hour),
	Timezone:     "America/Bogota",
	Target:       scheduler.LambdaTarget{LambdaArn: arn, Payload: map[string]string{"id": id}},
})
if errors.Is(err, scheduler.ErrAlreadyExists) { … }
```

- `ScheduleTime` es un instante: `Timezone` solo cambia la zona en que AWS lo muestra.
- AWS borra la programación después de ejecutarla, y por eso `GetSchedule` da entonces `ErrNotFound`. Con `KeepAfterCompletion` se conserva y su nombre queda ocupado.
- **`UpdateSchedule` reemplaza todo**, también lo que dejes vacío.
- Si el destino falla, se intenta 3 veces en una hora. `RetryPolicy` lo cambia; con `MaxAttempts: 0` no se repite.
- El destino puede ejecutarse más de una vez: debe tolerarlo.
- `NewWebhookSchedule` arma una llamada HTTP por medio de una función Lambda.
- Las etiquetas (`Tags`) se escriben en la descripción, porque AWS solo etiqueta grupos.

## Permisos de IAM

El servicio: `scheduler:CreateSchedule`, `scheduler:GetSchedule`, `scheduler:UpdateSchedule` y `scheduler:DeleteSchedule`, más `iam:PassRole` sobre el rol de `ROLE_ARN`. Ese rol: `lambda:InvokeFunction`, y permitir que `scheduler.amazonaws.com` lo asuma.

## Pasar de `messaging/scheduler`

| 2.0.1 | 0.8 |
|---|---|
| `messaging/scheduler` | `scheduler` |
| Un nombre con caracteres no válidos o una ventana fuera de rango los rechazaba AWS | Error antes de llamar |
| Una programación ejecutada seguía en AWS, con su nombre ocupado | Se borra sola, salvo con `KeepAfterCompletion` |
| `RetryPolicy{MaxAttempts: 0}` eran 3 intentos | Es no repetir. Sin `RetryPolicy` siguen siendo 3 |
| Interfaz `Scheduler` | Es un struct: si la simulabas en pruebas, define la interfaz en tu código |
| — | `ErrNotFound`, `ErrAlreadyExists` y `Client()` |

Las variables de entorno no cambian.
