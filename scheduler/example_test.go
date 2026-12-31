package scheduler_test

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/juanMaAV92/go-utils/logger"
	"github.com/juanMaAV92/go-utils/scheduler"
)

func Example() {
	ctx := context.Background()
	cfg, err := scheduler.ConfigFromEnv("SCHEDULER")
	if err != nil {
		log.Fatal(err)
	}
	schedules, err := scheduler.New(ctx, cfg, logger.New("reminders", "production"))
	if err != nil {
		log.Fatal(err)
	}
	_, err = schedules.CreateSchedule(ctx, scheduler.ScheduleConfig{
		Name: "reminder-1", ScheduleTime: time.Now().Add(24 * time.Hour), Timezone: "America/Bogota",
		Target: scheduler.LambdaTarget{LambdaArn: "arn:aws:lambda:us-east-1:123456789012:function:remind", Payload: map[string]string{"id": "1"}},
	})
	if err != nil && !errors.Is(err, scheduler.ErrAlreadyExists) {
		log.Fatal(err)
	}
}
