package sqs_test

import (
	"context"
	"log"
	"net/http"
	"time"

	"github.com/juanMaAV92/go-utils/logger"
	"github.com/juanMaAV92/go-utils/sqs"
	"github.com/juanMaAV92/go-utils/web"
)

type Order struct {
	ID string `json:"id"`
}

func Example() {
	ctx := context.Background()
	logs := logger.New("orders", "production")
	cfg, err := sqs.ConfigFromEnv("SQS")
	if err != nil {
		log.Fatal(err)
	}
	client, err := sqs.NewClient(ctx, cfg)
	if err != nil {
		log.Fatal(err)
	}
	producerCfg, err := sqs.ProducerConfigFromEnv("ORDER_SQS")
	if err != nil {
		log.Fatal(err)
	}
	producer, err := sqs.NewProducer(client, logs, producerCfg, "orders")
	if err != nil {
		log.Fatal(err)
	}
	msgs := []*sqs.Message{{Body: `{"id":"1"}`}, {Body: `{"id":"2"}`}}
	if res, err := producer.SendBatch(ctx, msgs); err != nil && res != nil {
		for _, f := range res.Failed {
			log.Printf("message %d: %s", f.Index, f.Code)
		}
	}
}

// The consumer stops before the database closes, because Run closes in reverse order.
func Example_withServer() {
	logs := logger.New("orders", "production")
	var db interface{ Close(context.Context) error } // your database
	var process func(ctx context.Context, o Order) error

	cfg, err := sqs.ConsumerConfigFromEnv("ORDER_SQS")
	if err != nil {
		log.Fatal(err)
	}
	client, err := sqs.NewClient(context.Background(), sqs.Config{Region: "us-east-1"})
	if err != nil {
		log.Fatal(err)
	}
	consumer, err := sqs.NewConsumer(client, sqs.JSON(process), logs, cfg, "orders")
	if err != nil {
		log.Fatal(err)
	}

	total := cfg.ShutdownTimeout + 10*time.Second // the consumer, and then the database
	srv := web.NewServer(":8080", http.NotFoundHandler(), logs, web.WithCloseTimeout(total))
	srv.OnClose("database", db.Close)

	ctx, stop := context.WithCancel(context.Background())
	stopped := make(chan error, 1)
	go func() { stopped <- consumer.Start(ctx) }()
	srv.OnClose("consumer", func(ctx context.Context) error {
		stop()
		select {
		case err := <-stopped:
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	})
	if err := srv.Run(context.Background()); err != nil {
		log.Fatal(err)
	}
}
