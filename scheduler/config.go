package scheduler

import "github.com/juanMaAV92/go-utils/env"

// Config says where the schedules are.
type Config struct {
	Region   string `env:"REGION,required"`
	Endpoint string `env:"ENDPOINT"`          // empty is AWS; set it for a local one
	RoleArn  string `env:"ROLE_ARN,required"` // the role with which AWS calls the targets
}

// ConfigFromEnv reads a Config from the environment: with "SCHEDULER", from
// SCHEDULER_REGION, SCHEDULER_ENDPOINT and SCHEDULER_ROLE_ARN.
func ConfigFromEnv(prefix string) (Config, error) {
	return env.Load[Config](env.WithPrefix(prefix))
}
