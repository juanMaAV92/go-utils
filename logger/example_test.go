package logger_test

import (
	"context"

	"github.com/juanMaAV92/go-utils/logger"
)

func Example() {
	log := logger.New("orders", "production", logger.WithSensitiveKeys("email"))
	log.Info(context.Background(), "order.create", "order created", "order_id", "ord_123", "email", "ana@example.com")
	// {"time":"…","level":"INFO","message":"order created","service":"orders","step":"order.create","order_id":"ord_123","email":"[FILTERED]"}
}
