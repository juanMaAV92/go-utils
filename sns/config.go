package sns

import (
	"context"

	awssns "github.com/aws/aws-sdk-go-v2/service/sns"
	"github.com/juanMaAV92/go-utils/env"
	"github.com/juanMaAV92/go-utils/internal/awsclient"
)

// Config says where the topics are.
type Config struct {
	Region   string `env:"REGION,required"`
	Endpoint string `env:"ENDPOINT"` // empty is AWS; set it for a local one
}

// ConfigFromEnv reads a Config from the environment: with "SNS", from SNS_REGION and
// SNS_ENDPOINT.
func ConfigFromEnv(prefix string) (Config, error) {
	return env.Load[Config](env.WithPrefix(prefix))
}

// NewClient returns a client with the credentials of the environment, for any number of
// producers. It does not connect. opts change what Config does not cover.
func NewClient(ctx context.Context, cfg Config, opts ...func(*awssns.Options)) (*awssns.Client, error) {
	awsCfg, err := awsclient.Load(ctx, cfg.Region)
	if err != nil {
		return nil, err
	}
	return awssns.NewFromConfig(awsCfg, append([]func(*awssns.Options){func(o *awssns.Options) {
		if cfg.Endpoint != "" {
			o.BaseEndpoint = &cfg.Endpoint
		}
	}}, opts...)...), nil
}
