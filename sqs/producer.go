// Package sqs sends messages to Amazon SQS and processes them, keeping the trace.
package sqs

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	awssqs "github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/aws/smithy-go"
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
	maxBatch   = 10
	maxBytes   = 1 << 20 // of a message, and of all those of a request together
)

// api is what this package uses of the SDK.
type api interface {
	SendMessage(ctx context.Context, in *awssqs.SendMessageInput, opts ...func(*awssqs.Options)) (*awssqs.SendMessageOutput, error)
	SendMessageBatch(ctx context.Context, in *awssqs.SendMessageBatchInput, opts ...func(*awssqs.Options)) (*awssqs.SendMessageBatchOutput, error)
	ReceiveMessage(ctx context.Context, in *awssqs.ReceiveMessageInput, opts ...func(*awssqs.Options)) (*awssqs.ReceiveMessageOutput, error)
	DeleteMessageBatch(ctx context.Context, in *awssqs.DeleteMessageBatchInput, opts ...func(*awssqs.Options)) (*awssqs.DeleteMessageBatchOutput, error)
	ChangeMessageVisibilityBatch(ctx context.Context, in *awssqs.ChangeMessageVisibilityBatchInput, opts ...func(*awssqs.Options)) (*awssqs.ChangeMessageVisibilityBatchOutput, error)
}

// ProducerConfig says where to send.
type ProducerConfig struct {
	QueueURL string `env:"QUEUE_URL,required"`
}

// ProducerConfigFromEnv reads a ProducerConfig from the environment: with "SQS", from
// SQS_QUEUE_URL.
func ProducerConfigFromEnv(prefix string) (ProducerConfig, error) {
	return env.Load[ProducerConfig](env.WithPrefix(prefix))
}

// Message is what is sent.
type Message struct {
	Body       string
	Attributes map[string]string // up to 10; the trace goes there too, if it fits

	// MessageGroupId is required in a FIFO queue: its messages arrive in order.
	MessageGroupId string
	// MessageDeduplicationId is only for a FIFO queue, which ignores a message that
	// repeats it within 5 minutes. It is required unless the queue uses the content.
	MessageDeduplicationId string
}

// Producer sends messages to one queue. It is safe for concurrent use.
type Producer struct {
	client api
	queue  string
	fifo   bool
	name   string
	log    logger.Logger
	calls  awsclient.Client
}

// NewProducer creates a Producer. name identifies it in logs and traces. log is optional.
func NewProducer(client *awssqs.Client, log logger.Logger, cfg ProducerConfig, name string) (*Producer, error) {
	switch {
	case client == nil:
		return nil, errors.New("sqs: the client is required")
	case cfg.QueueURL == "":
		return nil, errors.New("sqs: the URL of the queue is required")
	case name == "":
		return nil, errors.New("sqs: the name is required")
	}
	return newProducer(client, log, cfg.QueueURL, name), nil
}

func newProducer(client api, log logger.Logger, queue, name string) *Producer {
	return &Producer{
		client: client, queue: queue, fifo: strings.HasSuffix(queue, fifoSuffix), name: name, log: log,
		calls: awsclient.Client{Log: log, Tracer: otel.Tracer("github.com/juanMaAV92/go-utils/sqs")},
	}
}

// queueName is the end of its URL, which also has the number of the account.
func queueName(url string) string { return url[strings.LastIndexByte(url, '/')+1:] }

func queueAttributes(queue, client string, operation attribute.KeyValue) []attribute.KeyValue {
	return []attribute.KeyValue{
		semconv.MessagingSystemAWSSQS, operation, semconv.MessagingDestinationName(queueName(queue)), semconv.MessagingClientID(client),
	}
}

func (p *Producer) do(ctx context.Context, step string, fn func(ctx context.Context, call *awsclient.Call) error) error {
	return p.calls.Do(ctx, awsclient.Call{
		Step: step, Name: "send " + queueName(p.queue), Kind: trace.SpanKindProducer,
		Attrs: queueAttributes(p.queue, p.name, semconv.MessagingOperationTypeSend),
	}, fn)
}

// prepare validates a message and returns its attributes, and its size.
func (p *Producer) prepare(ctx context.Context, msg *Message) (map[string]types.MessageAttributeValue, int, error) {
	switch {
	case msg == nil || msg.Body == "":
		return nil, 0, errors.New("the body is required")
	case p.fifo && msg.MessageGroupId == "":
		return nil, 0, errors.New("MessageGroupId is required in a FIFO queue")
	}
	attrs, traced, err := msgattr.WithTrace(ctx, msg.Attributes)
	if err != nil {
		return nil, 0, err
	}
	size := len(msg.Body) + msgattr.Size(attrs)
	if size > maxBytes {
		return nil, 0, fmt.Errorf("it has %d bytes, more than %d", size, maxBytes)
	}
	if !traced && p.log != nil {
		p.log.Warning(ctx, "sqs.trace", "the trace was left out: the message has too many attributes", "producer", p.name)
	}
	out := make(map[string]types.MessageAttributeValue, len(attrs))
	for key, value := range attrs {
		out[key] = types.MessageAttributeValue{DataType: aws.String("String"), StringValue: &value}
	}
	return out, size, nil
}

// SendMessage sends a message. If the answer is lost it is sent again, so it may arrive
// twice, except in a FIFO queue.
func (p *Producer) SendMessage(ctx context.Context, msg *Message) error {
	return p.do(ctx, "sqs.send_message", func(ctx context.Context, call *awsclient.Call) error {
		attrs, _, err := p.prepare(ctx, msg)
		if err != nil {
			return fmt.Errorf("sqs: the message is not valid: %w", err)
		}
		call.Add(semconv.MessagingMessageBodySize(len(msg.Body)))
		out, err := p.client.SendMessage(ctx, &awssqs.SendMessageInput{
			QueueUrl: &p.queue, MessageBody: &msg.Body, MessageAttributes: attrs,
			MessageGroupId: optional(msg.MessageGroupId), MessageDeduplicationId: optional(msg.MessageDeduplicationId),
		})
		if err != nil {
			return awsclient.Error("sqs: send message", err)
		}
		call.Add(semconv.MessagingMessageID(aws.ToString(out.MessageId)))
		return nil
	})
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// NotSent is the code of a message that was not even tried, because of an earlier one.
const NotSent = "NotSent"

// BatchResult says what happened to each message.
type BatchResult struct {
	SuccessCount int
	FailedCount  int
	Failed       []BatchFailure // in order
}

// BatchFailure is a message that was not sent.
type BatchFailure struct {
	Index  int    // its position in what was given to SendBatch
	Code   string // the one of AWS, NotSent, or "" if AWS did not answer
	Reason string
}

// SendBatch sends any number of messages, up to 10 in each request. If one is not valid
// it sends nothing. If some fail it returns an error and also a BatchResult, to send
// again only those.
//
// A failure of one message does not stop the rest, except in a FIFO queue, where they
// would arrive out of order. One of a whole request does: its messages, and only those,
// may have been sent if their code is empty.
func (p *Producer) SendBatch(ctx context.Context, msgs []*Message) (*BatchResult, error) {
	var res *BatchResult
	err := p.do(ctx, "sqs.send_batch", func(ctx context.Context, call *awsclient.Call) error {
		call.Add(semconv.MessagingBatchMessageCount(len(msgs)))
		requests, err := p.split(ctx, msgs)
		if err != nil {
			return err
		}
		res = &BatchResult{}
		var cause error
		sent := 0
		for _, entries := range requests {
			if cause != nil || p.fifo && len(res.Failed) > 0 {
				break
			}
			cause = p.sendRequest(ctx, entries, res)
			sent += len(entries)
		}
		for i := sent; i < len(msgs); i++ {
			res.Failed = append(res.Failed, BatchFailure{Index: i, Code: NotSent})
		}
		res.FailedCount = len(res.Failed)
		call.Add(attribute.Int("messaging.batch.failed_count", res.FailedCount))
		if res.FailedCount == 0 {
			return nil
		}
		text := fmt.Sprintf("sqs: %d of %d messages were not sent", res.FailedCount, len(msgs))
		if cause != nil {
			return awsclient.Error(text, cause)
		}
		return fmt.Errorf("%s: %s", text, res.Failed[0].Code)
	})
	return res, err
}

// split groups the messages in requests. The id of each entry is its position.
func (p *Producer) split(ctx context.Context, msgs []*Message) ([][]types.SendMessageBatchRequestEntry, error) {
	if len(msgs) == 0 {
		return nil, errors.New("sqs: the batch is empty")
	}
	var out [][]types.SendMessageBatchRequestEntry
	bytes := 0
	for i, msg := range msgs {
		attrs, size, err := p.prepare(ctx, msg)
		if err != nil {
			return nil, fmt.Errorf("sqs: the message %d is not valid: %w", i, err)
		}
		if last := len(out) - 1; last < 0 || len(out[last]) == maxBatch || bytes+size > maxBytes {
			out, bytes = append(out, nil), 0
		}
		bytes += size
		last := len(out) - 1
		out[last] = append(out[last], types.SendMessageBatchRequestEntry{
			Id: aws.String(strconv.Itoa(i)), MessageBody: &msg.Body, MessageAttributes: attrs,
			MessageGroupId: optional(msg.MessageGroupId), MessageDeduplicationId: optional(msg.MessageDeduplicationId),
		})
	}
	return out, nil
}

func (p *Producer) sendRequest(ctx context.Context, entries []types.SendMessageBatchRequestEntry, res *BatchResult) error {
	out, err := p.client.SendMessageBatch(ctx, &awssqs.SendMessageBatchInput{QueueUrl: &p.queue, Entries: entries})
	if err != nil {
		failure := BatchFailure{Code: awsclient.Code(err), Reason: err.Error()}
		if answer, ok := errors.AsType[smithy.APIError](err); ok {
			failure.Reason = answer.ErrorMessage()
		}
		for _, e := range entries {
			failure.Index, _ = strconv.Atoi(*e.Id)
			res.Failed = append(res.Failed, failure)
		}
		return err
	}
	failed := make(map[string]types.BatchResultErrorEntry, len(out.Failed))
	for _, f := range out.Failed {
		failed[aws.ToString(f.Id)] = f
	}
	for _, e := range entries {
		if f, ok := failed[*e.Id]; ok {
			i, _ := strconv.Atoi(*e.Id)
			res.Failed = append(res.Failed, BatchFailure{i, aws.ToString(f.Code), aws.ToString(f.Message)})
		} else {
			res.SuccessCount++
		}
	}
	return nil
}
