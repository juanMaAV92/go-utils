package s3

import "github.com/juanMaAV92/go-utils/env"

// Config says where the buckets are.
type Config struct {
	Region   string `env:"REGION,required"`
	Endpoint string `env:"ENDPOINT"` // empty is AWS; set it for a local one
}

// ConfigFromEnv reads a Config from the environment: with "S3", from S3_REGION and
// S3_ENDPOINT.
func ConfigFromEnv(prefix string) (Config, error) {
	return env.Load[Config](env.WithPrefix(prefix))
}
