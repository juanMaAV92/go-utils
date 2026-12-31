package sns_test

import (
	"context"
	"log"

	"github.com/juanMaAV92/go-utils/logger"
	"github.com/juanMaAV92/go-utils/sns"
)

func Example() {
	ctx := context.Background()
	cfg, err := sns.ConfigFromEnv("SNS")
	if err != nil {
		log.Fatal(err)
	}
	client, err := sns.NewClient(ctx, cfg)
	if err != nil {
		log.Fatal(err)
	}
	producerCfg, err := sns.ProducerConfigFromEnv("ORDER_SNS")
	if err != nil {
		log.Fatal(err)
	}
	producer, err := sns.NewProducer(client, logger.New("orders", "production"), producerCfg, "orders")
	if err != nil {
		log.Fatal(err)
	}
	if err := producer.Publish(ctx, &sns.Message{Body: `{"id":"1"}`, Attributes: map[string]string{"kind": "created"}}); err != nil {
		log.Print(err)
	}
}
