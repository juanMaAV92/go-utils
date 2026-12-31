# sqs

Productor y consumidor de Amazon SQS. El consumidor recibe solo lo que puede procesar, reserva cada mensaje mientras trabaja y borra por lotes.

```go
cfg, err := sqs.ConfigFromEnv("SQS") // SQS_REGION, SQS_ENDPOINT
client, err := sqs.NewClient(ctx, cfg) // uno para todas las colas
```

Los ejemplos completos están en [`example_test.go`](example_test.go).

## Enviar

```go
producerCfg, err := sqs.ProducerConfigFromEnv("ORDER_SQS") // ORDER_SQS_QUEUE_URL
producer, err := sqs.NewProducer(client, log, producerCfg, "orders")

err = producer.SendMessage(ctx, &sqs.Message{Body: body, Attributes: map[string]string{"kind": "created"}})

res, err := producer.SendBatch(ctx, msgs) // los que quieras: van de 10 en 10
for _, f := range res.Failed {            // si err != nil y res no es nil
	retry = append(retry, msgs[f.Index])
}
```

- Si un mensaje del lote no es válido, no se envía ninguno y `res` es `nil`.
- Si falla una petición completa, las siguientes no se intentan: quedan en `Failed` con el código `NotSent`. En una cola FIFO, tampoco después de que falle un solo mensaje, para no romper el orden.
- La traza viaja en los atributos. Si ya hay 10, se envía sin ella y queda un `Warning`.
- Un mensaje, con sus atributos, llega a 1 MiB.

## Recibir

```go
consumerCfg, err := sqs.ConsumerConfigFromEnv("ORDER_SQS")
consumer, err := sqs.NewConsumer(client, sqs.JSON(func(ctx context.Context, o Order) error {
	return orders.Process(ctx, o)
}), log, consumerCfg, "orders")

err = consumer.Start(ctx) // hasta que ctx termine
```

| Resultado del manejador | Qué pasa con el mensaje |
|---|---|
| `nil` | Se borra |
| Un error o un `panic` | Vuelve a llegar cuando vence su visibilidad |
| No termina en `MaxProcessingTime` | Se cancela su `ctx` con `ErrTooSlow` y vuelve a llegar |
| SQS deja de reservarlo, por ejemplo sin red | Se cancela su `ctx` con `ErrLeaseLost`: otro consumidor puede tenerlo |

`JSON` devuelve un error, sin mostrar el contenido, si el cuerpo no es válido. Para el cuerpo sin decodificar está `HandlerFunc`. `FromContext(ctx)` da el id, el grupo, los atributos y cuántas veces ha llegado el mensaje. Si vino por un tópico de SNS, el sobre ya está quitado.

### Lo que tu servicio debe cumplir

- **Tolera repeticiones.** SQS entrega *al menos una vez*. Renovar la reserva reduce las repeticiones, no las elimina: si el proceso muere de golpe (`SIGKILL`, sin memoria), puede repetirse lo que tenía en mano, incluido lo ya procesado y aún sin borrar. Son a lo sumo 20 mensajes con la configuración por defecto: `WORKER_POOL_SIZE` más otro tanto, o más 10 si es menor que 10. Un despliegue normal, con `SIGTERM`, termina los borrados antes de salir.
- **Obedece al `ctx`.** Un manejador que lo ignora conserva su lugar y sigue trabajando en un mensaje que ya puede tener otro.
- **Configura una cola de fallidos.** Sin ella, un mensaje dañado vuelve hasta que caduca.

### Configuración

| Variable | Por defecto | |
|---|---|---|
| `QUEUE_URL` | obligatoria | Si termina en `.fifo`, es FIFO |
| `WORKER_POOL_SIZE` | `10` | Mensajes que se procesan a la vez |
| `VISIBILITY_TIMEOUT` | `30s` | Lo que tarda en volver un mensaje que falló. **No tiene que cubrir el procesamiento**: se renueva solo. De `2s` a `12h` |
| `MAX_PROCESSING_TIME` | `10m` | Cuándo se abandona un mensaje. Hasta `11h` |
| `MAX_MESSAGES` | `10`; `1` en FIFO | Máximo por petición |
| `WAIT_TIME` | `20s` | Espera de cada petición si no hay mensajes. De `1s` a `20s` |
| `POLL_ERROR_BACKOFF` | `1s` | Espera antes de repetir lo que AWS no hizo |
| `SHUTDOWN_TIMEOUT` | `30s` | Plazo para terminar lo empezado |

Si tus manejadores son muy cortos y quieres más velocidad, sube `WORKER_POOL_SIZE`: cada lugar espera un viaje a AWS entre un mensaje y el siguiente. Con mensajes acumulados hay hasta 10 peticiones a la vez; tras un rato sin mensajes, una.

### Colas FIFO

Se pide un mensaje por petición. Con más, SQS llena la respuesta con mensajes del mismo grupo y, si falla el primero, los demás gastan un intento sin haberse procesado. A cambio hay cerca de una petición más por mensaje que pidiendo de a 10. Los grupos avanzan en paralelo.

Un mensaje que falla **detiene su grupo** hasta que se procesa o llega a la cola de fallidos. En ese momento el grupo sigue sin él y el orden ya no es completo. Si eso no es aceptable para tu caso, no uses cola de fallidos y vigila la edad del mensaje más antiguo.

### Apagado

Cuando `ctx` termina deja de recibir, espera `SHUTDOWN_TIMEOUT`, cancela lo que falte con `ErrShutdown` y le da 5 s más. `Start` devuelve `nil` si todo terminó y `ErrShutdown` si no, aunque un manejador no obedezca. Lo cancelado vuelve a la cola al instante, salvo lo que siga corriendo. Si SQS estaba entregando un mensaje justo al empezar el apagado, puede tardar `VISIBILITY_TIMEOUT` en volver.

El plazo de tu orquestador debe ser mayor que esa suma. En ECS, `stopTimeout` es de 30 s por defecto: súbelo o baja `SHUTDOWN_TIMEOUT`.

Junto a un `web.Server`, el consumidor se detiene antes de cerrar la base de datos: ver `Example_withServer` en [`example_test.go`](example_test.go).

## Permisos de IAM

| | |
|---|---|
| Productor | `sqs:SendMessage` |
| Consumidor | `sqs:ReceiveMessage`, `sqs:DeleteMessage` y `sqs:ChangeMessageVisibility` (**nuevo**: sin él, un mensaje que tarda más que `VISIBILITY_TIMEOUT` se cancela y no se completa nunca) |

Si la cola está cifrada con una llave propia de KMS: `kms:Decrypt`, y `kms:GenerateDataKey` para enviar.

## Pasar de `messaging/sqs`

| 2.0.1 | 0.8 |
|---|---|
| `messaging/sqs`, `.../producer`, `.../consumer` | Un solo paquete: `sqs` |
| `sqs.NewClient(ctx, cfg, log)` | `sqs.NewClient(ctx, cfg)` |
| `producer.New`, `producer.ConfigFromEnv` | `sqs.NewProducer`, `sqs.ProducerConfigFromEnv` |
| `consumer.New`, `consumer.ConfigFromEnv` | `sqs.NewConsumer`, `sqs.ConsumerConfigFromEnv` |
| `WAIT_TIME_SECONDS=20` | `WAIT_TIME=20s`. Si queda la vieja, es un error al arrancar |
| `VISIBILITY_TIMEOUT=30` | `VISIBILITY_TIMEOUT=30s`. Sin unidad es un error |
| Valores fuera de rango, corregidos en silencio | Error en `NewConsumer`, con todos juntos |
| `Start` devolvía `ctx.Err()` | `nil` si terminó bien |
| Un `panic` terminaba el proceso | Es un error de ese mensaje |
| `BatchResult.FailedIds` | `BatchResult.Failed`: cada fallo con su posición, código y razón |
| Permisos: recibir y borrar | También `sqs:ChangeMessageVisibility` |
| Interfaces `Producer` y `Consumer` | Son structs: si las simulabas en pruebas, define la interfaz en tu código |
| `WAIT_TIME_SECONDS=0` | No hay equivalente: lo mínimo es `1s` |
| FIFO pedía de a 10 | De a 1; `MAX_MESSAGES` mayor es un error |
