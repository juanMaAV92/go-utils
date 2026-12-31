package sns

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awssns "github.com/aws/aws-sdk-go-v2/service/sns"
	awssqs "github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/juanMaAV92/go-utils/internal/awstest"
	"github.com/juanMaAV92/go-utils/internal/logtest"
	"github.com/juanMaAV92/go-utils/logger"
	"github.com/juanMaAV92/go-utils/sqs"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

func TestMain(m *testing.M) {
	otel.SetTextMapPropagator(propagation.TraceContext{})
	awstest.Main(m)
}

// topic returns a topic with a queue subscribed to it, and a way to read one message.
func topic(t *testing.T, suffix string) (*awssns.Client, string, func() string) {
	t.Helper()
	ctx, endpoint, name := t.Context(), awstest.Endpoint(t), awstest.Name(t)+suffix
	c, err := NewClient(ctx, Config{Region: "us-east-1", Endpoint: endpoint})
	if err != nil {
		t.Fatal(err)
	}
	queues, err := sqs.NewClient(ctx, sqs.Config{Region: "us-east-1", Endpoint: endpoint})
	if err != nil {
		t.Fatal(err)
	}
	queueAttrs, topicAttrs := map[string]string{}, map[string]string{}
	if suffix != "" {
		queueAttrs["FifoQueue"], topicAttrs["FifoTopic"] = "true", "true"
	}
	created, err := c.CreateTopic(ctx, &awssns.CreateTopicInput{Name: &name, Attributes: topicAttrs})
	if err != nil {
		t.Fatal(err)
	}
	queue, err := queues.CreateQueue(ctx, &awssqs.CreateQueueInput{QueueName: &name, Attributes: queueAttrs})
	if err != nil {
		t.Fatal(err)
	}
	arn := "arn:aws:sqs:us-east-1:000000000000:" + name
	if _, err := c.Subscribe(ctx, &awssns.SubscribeInput{TopicArn: created.TopicArn, Protocol: aws.String("sqs"), Endpoint: &arn}); err != nil {
		t.Fatal(err)
	}
	return c, *created.TopicArn, func() string {
		t.Helper()
		out, err := queues.ReceiveMessage(ctx, &awssqs.ReceiveMessageInput{QueueUrl: queue.QueueUrl, WaitTimeSeconds: 5})
		if err != nil || len(out.Messages) != 1 {
			t.Fatalf("got %+v, %v", out, err)
		}
		return *out.Messages[0].Body
	}
}

func producer(t *testing.T, c *awssns.Client, arn string, log logger.Logger) *Producer {
	t.Helper()
	p, err := NewProducer(c, log, ProducerConfig{TopicArn: arn}, "orders")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestConfigFromEnv(t *testing.T) {
	_, base := ConfigFromEnv("ORDER_SNS")
	_, prod := ProducerConfigFromEnv("ORDER_SNS")
	for want, err := range map[string]error{"ORDER_SNS_REGION": base, "ORDER_SNS_TOPIC_ARN": prod} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("got %v", err)
		}
	}
	c := awssns.New(awssns.Options{})
	for name, build := range map[string]func() (*Producer, error){
		"client": func() (*Producer, error) { return NewProducer(nil, nil, ProducerConfig{"a"}, "n") },
		"topic":  func() (*Producer, error) { return NewProducer(c, nil, ProducerConfig{}, "n") },
		"name":   func() (*Producer, error) { return NewProducer(c, nil, ProducerConfig{"a"}, "") },
	} {
		if _, err := build(); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func TestPublish_Attributes(t *testing.T) {
	c, arn, next := topic(t, fifoSuffix)
	msg := &Message{Body: "hello", Subject: "s", Attributes: map[string]string{"kind": "a"}, MessageGroupId: "g", MessageDeduplicationId: "d"}
	spans := tracetest.NewInMemoryExporter()
	before := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSyncer(spans)))
	defer otel.SetTracerProvider(before)
	if err := producer(t, c, arn, nil).Publish(t.Context(), msg); err != nil {
		t.Fatal(err)
	}
	var got struct {
		Subject, Message  string
		MessageAttributes map[string]struct{ Value string }
	}
	if err := json.Unmarshal([]byte(next()), &got); err != nil {
		t.Fatal(err)
	}
	traceID := spans.GetSpans()[0].SpanContext.TraceID().String()
	if got.Message != "hello" || got.Subject != "s" || got.MessageAttributes["kind"].Value != "a" || !strings.Contains(got.MessageAttributes["traceparent"].Value, traceID) {
		t.Errorf("got %+v", got)
	}
}

func TestPublish_Invalid(t *testing.T) {
	p := newProducer(nil, nil, "arn:t.fifo", "n") // it would panic if it published
	attrs := map[string]string{}
	for i := range 11 {
		attrs[strconv.Itoa(i)] = "v"
	}
	for name, msg := range map[string]*Message{
		"nil":        nil,
		"empty":      {MessageGroupId: "g"},
		"too big":    {MessageGroupId: "g", Body: strings.Repeat("x", maxBytes+1)},
		"attributes": {MessageGroupId: "g", Body: "b", Attributes: attrs},
		"no group":   {Body: "b"},
	} {
		if err := p.Publish(t.Context(), msg); err == nil {
			t.Errorf("%s: it was published", name)
		}
	}
}

func TestSpans_WithoutTheBody(t *testing.T) {
	c, arn, _ := topic(t, "")
	spans, log := tracetest.NewInMemoryExporter(), &logtest.Recorder{}
	before := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSyncer(spans)))
	defer otel.SetTracerProvider(before)
	attrs := map[string]string{}
	for i := range 10 { // the trace does not fit
		attrs["k"+strconv.Itoa(i)] = "hunter2"
	}
	msg := &Message{Body: "hunter2", Subject: "hunter2", Attributes: attrs}
	if err := producer(t, c, arn, log).Publish(t.Context(), msg); err != nil {
		t.Fatal(err)
	}
	if len(log.Entries(logger.WarningLevel)) != 1 {
		t.Errorf("got %s", log.Text())
	}
	err := producer(t, c, arn+"-missing", log).Publish(t.Context(), msg)
	got := spans.GetSpans()
	if err == nil || len(got) != 2 || got[0].Status.Code != codes.Unset || got[1].Status.Code != codes.Error {
		t.Fatalf("got %v, %+v", err, got)
	}
	fields := map[string]string{}
	for _, a := range got[0].Attributes {
		fields[string(a.Key)] = a.Value.String()
	}
	name := arn[strings.LastIndex(arn, ":")+1:]
	if got[0].Name != "publish "+name || got[0].SpanKind != trace.SpanKindProducer || fields["messaging.system"] != "aws.sns" ||
		fields["messaging.destination.name"] != name || fields["messaging.message.id"] == "" || fields["messaging.client.id"] != "orders" {
		t.Errorf("got %s %v", got[0].Name, fields)
	}
	if text := fmt.Sprintf("%v %s %+v", err, log.Text(), got); strings.Contains(text, "hunter2") {
		t.Errorf("got %s", text)
	}
}
