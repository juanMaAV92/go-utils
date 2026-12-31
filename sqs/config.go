package sqs

import (
	"context"

	awssqs "github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/juanMaAV92/go-utils/env"
	"github.com/juanMaAV92/go-utils/internal/awsclient"
)

// Config says where the queues are.
type Config struct {
	Region   string `env:"REGION,required"`
	Endpoint string `env:"ENDPOINT"` // empty is AWS; set it for a local one
}

// ConfigFromEnv reads a Config from the environment: with "SQS", from SQS_REGION and
// SQS_ENDPOINT.
func ConfigFromEnv(prefix string) (Config, error) {
	return env.Load[Config](env.WithPrefix(prefix))
}

// NewClient returns a client with the credentials of the environment, for any number of
// producers and consumers. It does not connect. opts change what Config does not cover.
func NewClient(ctx context.Context, cfg Config, opts ...func(*awssqs.Options)) (*awssqs.Client, error) {
	awsCfg, err := awsclient.Load(ctx, cfg.Region)
	if err != nil {
		return nil, err
	}
	return awssqs.NewFromConfig(awsCfg, append([]func(*awssqs.Options){func(o *awssqs.Options) {
		if cfg.Endpoint != "" {
			o.BaseEndpoint = &cfg.Endpoint
		}
	}}, opts...)...), nil
}
