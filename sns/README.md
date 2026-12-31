# sns

Publica en un tópico de Amazon SNS, con la traza en los atributos.

```go
cfg, err := sns.ConfigFromEnv("SNS") // SNS_REGION, SNS_ENDPOINT
client, err := sns.NewClient(ctx, cfg)

producerCfg, err := sns.ProducerConfigFromEnv("ORDER_SNS") // ORDER_SNS_TOPIC_ARN
producer, err := sns.NewProducer(client, log, producerCfg, "orders")

err = producer.Publish(ctx, &sns.Message{Body: body, Attributes: map[string]string{"kind": "created"}})
```

- El consumidor de [`sqs`](../sqs/) quita el sobre de SNS y continúa la traza. También funciona con *raw message delivery*.
- En un tópico FIFO, `MessageGroupId` es obligatorio.
- Si se pierde la respuesta se publica de nuevo, así que un mensaje puede llegar dos veces.
- Un mensaje, con sus atributos, llega a 256 KB.

Permiso de IAM: `sns:Publish`. Con una llave propia de KMS, también `kms:GenerateDataKey` y `kms:Decrypt`.

## Pasar de `messaging/sns`

| 2.0.1 | 0.8 |
|---|---|
| `messaging/sns`, `messaging/sns/producer` | `sns` |
| `sns.NewClient(ctx, cfg, log)` | `sns.NewClient(ctx, cfg)` |
| `producer.New`, `producer.ConfigFromEnv` | `sns.NewProducer`, `sns.ProducerConfigFromEnv` |
| Interfaz `Producer` | Es un struct: si la simulabas en pruebas, define la interfaz en tu código |

Las variables de entorno no cambian.
