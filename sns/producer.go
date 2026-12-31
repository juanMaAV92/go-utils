// Package sns publishes messages to Amazon SNS, keeping the trace.
package sns

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	awssns "github.com/aws/aws-sdk-go-v2/service/sns"
	"github.com/aws/aws-sdk-go-v2/service/sns/types"
	"github.com/juanMaAV92/go-utils/env"
	"github.com/juanMaAV92/go-utils/internal/awsclient"
	"github.com/juanMaAV92/go-utils/internal/msgattr"
	"github.com/juanMaAV92/go-utils/logger"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	semconv "go.opentelemetry.io/otel/semconv/v1.34.0"
	"go.opentelemetry.io/otel/trace"
)

const (
	fifoSuffix = ".fifo"
	maxBytes   = 256 << 10
)

// ProducerConfig says where to publish.
type ProducerConfig struct {
	TopicArn string `env:"TOPIC_ARN,required"`
}

// ProducerConfigFromEnv reads a ProducerConfig from the environment: with "SNS", from
// SNS_TOPIC_ARN.
func ProducerConfigFromEnv(prefix string) (ProducerConfig, error) {
	return env.Load[ProducerConfig](env.WithPrefix(prefix))
}

// Message is what is published.
type Message struct {
	Body       string
	Attributes map[string]string // up to 10; the trace goes there too, if it fits
	Subject    string            // optional; of the emails, for example

	// MessageGroupId is required in a FIFO topic: its messages arrive in order.
	MessageGroupId string
	// MessageDeduplicationId is only for a FIFO topic, which ignores a message that
	// repeats it within 5 minutes. It is required unless the topic uses the content.
	MessageDeduplicationId string
}

// Producer publishes to one topic. It is safe for concurrent use.
type Producer struct {
	client *awssns.Client
	topic  string
	name   string
	log    logger.Logger
	calls  awsclient.Client
}

// NewProducer creates a Producer. name identifies it in logs and traces. log is optional.
func NewProducer(client *awssns.Client, log logger.Logger, cfg ProducerConfig, name string) (*Producer, error) {
	switch {
	case client == nil:
		return nil, errors.New("sns: the client is required")
	case cfg.TopicArn == "":
		return nil, errors.New("sns: the ARN of the topic is required")
	case name == "":
		return nil, errors.New("sns: the name is required")
	}
	return newProducer(client, log, cfg.TopicArn, name), nil
}

func newProducer(client *awssns.Client, log logger.Logger, topic, name string) *Producer {
	return &Producer{client, topic, name, log, awsclient.Client{Log: log, Tracer: otel.Tracer("github.com/juanMaAV92/go-utils/sns")}}
}

// Publish sends a message to all those subscribed to the topic. If the answer is lost it
// is sent again, so it may arrive twice, except in a FIFO topic.
func (p *Producer) Publish(ctx context.Context, msg *Message) error {
	topic := p.topic[strings.LastIndexByte(p.topic, ':')+1:]
	return p.calls.Do(ctx, awsclient.Call{
		Step: "sns.publish", Name: "publish " + topic, Kind: trace.SpanKindProducer,
		Attrs: []attribute.KeyValue{
			semconv.MessagingSystemKey.String("aws.sns"), semconv.MessagingOperationTypeSend,
			semconv.MessagingDestinationName(topic), semconv.MessagingClientID(p.name),
		},
	}, func(ctx context.Context, call *awsclient.Call) error {
		attrs, err := p.prepare(ctx, msg)
		if err != nil {
			return fmt.Errorf("sns: the message is not valid: %w", err)
		}
		call.Add(semconv.MessagingMessageBodySize(len(msg.Body)))
		out, err := p.client.Publish(ctx, &awssns.PublishInput{
			TopicArn: &p.topic, Message: &msg.Body, MessageAttributes: attrs, Subject: optional(msg.Subject),
			MessageGroupId: optional(msg.MessageGroupId), MessageDeduplicationId: optional(msg.MessageDeduplicationId),
		})
		if err != nil {
			return awsclient.Error("sns: publish", err)
		}
		call.Add(semconv.MessagingMessageID(aws.ToString(out.MessageId)))
		return nil
	})
}

func (p *Producer) prepare(ctx context.Context, msg *Message) (map[string]types.MessageAttributeValue, error) {
	switch {
	case msg == nil || msg.Body == "":
		return nil, errors.New("the body is required")
	case strings.HasSuffix(p.topic, fifoSuffix) && msg.MessageGroupId == "":
		return nil, errors.New("MessageGroupId is required in a FIFO topic")
	}
	attrs, traced, err := msgattr.WithTrace(ctx, msg.Attributes)
	if err != nil {
		return nil, err
	}
	if size := len(msg.Body) + msgattr.Size(attrs); size > maxBytes {
		return nil, fmt.Errorf("it has %d bytes, more than %d", size, maxBytes)
	}
	if !traced && p.log != nil {
		p.log.Warning(ctx, "sns.trace", "the trace was left out: the message has too many attributes", "producer", p.name)
	}
	out := make(map[string]types.MessageAttributeValue, len(attrs))
	for key, value := range attrs {
		out[key] = types.MessageAttributeValue{DataType: aws.String("String"), StringValue: &value}
	}
	return out, nil
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
