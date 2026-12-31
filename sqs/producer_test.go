package sqs

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awssqs "github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/aws/smithy-go"
	"github.com/juanMaAV92/go-utils/internal/awstest"
	"github.com/juanMaAV92/go-utils/internal/logtest"
	"github.com/juanMaAV92/go-utils/logger"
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

func newClient(t *testing.T) *awssqs.Client {
	t.Helper()
	c, err := NewClient(t.Context(), Config{Region: "us-east-1", Endpoint: awstest.Endpoint(t)})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func newQueue(t *testing.T, c *awssqs.Client, suffix string, attributes ...string) string {
	t.Helper()
	attrs := map[string]string{}
	if suffix == fifoSuffix {
		attrs["FifoQueue"] = "true"
	}
	for i := 0; i < len(attributes); i += 2 {
		attrs[attributes[i]] = attributes[i+1]
	}
	out, err := c.CreateQueue(t.Context(), &awssqs.CreateQueueInput{QueueName: aws.String(awstest.Name(t) + suffix), Attributes: attrs})
	if err != nil {
		t.Fatal(err)
	}
	return *out.QueueUrl
}

func receive(t *testing.T, c *awssqs.Client, queue string) []types.Message {
	t.Helper()
	out, err := c.ReceiveMessage(t.Context(), &awssqs.ReceiveMessageInput{
		QueueUrl: &queue, MaxNumberOfMessages: 10, WaitTimeSeconds: 1, VisibilityTimeout: 60,
		MessageAttributeNames: []string{"All"}, MessageSystemAttributeNames: []types.MessageSystemAttributeName{"All"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return out.Messages
}

func record(t *testing.T) *tracetest.InMemoryExporter {
	t.Helper()
	spans := tracetest.NewInMemoryExporter()
	before := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSyncer(spans)))
	t.Cleanup(func() { otel.SetTracerProvider(before) })
	return spans
}

func producer(t *testing.T, c *awssqs.Client, queue string, log logger.Logger) *Producer {
	t.Helper()
	p, err := NewProducer(c, log, ProducerConfig{QueueURL: queue}, "orders")
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestConfigFromEnv(t *testing.T) {
	_, base := ConfigFromEnv("ORDER_SQS")
	_, prod := ProducerConfigFromEnv("ORDER_SQS")
	for want, err := range map[string]error{"ORDER_SQS_REGION": base, "ORDER_SQS_QUEUE_URL": prod} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("got %v", err)
		}
	}
	if _, err := NewClient(t.Context(), Config{}); err == nil {
		t.Error("the region is required")
	}
	c := awssqs.New(awssqs.Options{})
	for name, err := range map[string]error{
		"client": second(NewProducer(nil, nil, ProducerConfig{"u"}, "n")),
		"queue":  second(NewProducer(c, nil, ProducerConfig{}, "n")),
		"name":   second(NewProducer(c, nil, ProducerConfig{"u"}, "")),
	} {
		if err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func second[T any](_ T, err error) error { return err }

func TestSend_Attributes(t *testing.T) {
	spans := record(t)
	c := newClient(t)
	queue := newQueue(t, c, fifoSuffix)
	p := producer(t, c, queue, nil)
	msg := &Message{Body: "hello", Attributes: map[string]string{"kind": "a"}, MessageGroupId: "g", MessageDeduplicationId: "d"}
	for range 2 { // the second one is a duplicate
		if err := p.SendMessage(t.Context(), msg); err != nil {
			t.Fatal(err)
		}
	}
	got := receive(t, c, queue)
	if len(got) != 1 || *got[0].Body != "hello" || got[0].Attributes["MessageGroupId"] != "g" || got[0].Attributes["MessageDeduplicationId"] != "d" {
		t.Fatalf("got %+v", got)
	}
	parent := aws.ToString(got[0].MessageAttributes["traceparent"].StringValue)
	if aws.ToString(got[0].MessageAttributes["kind"].StringValue) != "a" || !strings.Contains(parent, spans.GetSpans()[0].SpanContext.TraceID().String()) {
		t.Errorf("got %+v", got[0].MessageAttributes)
	}
}

func TestSend_TraceDoesNotFit(t *testing.T) {
	record(t)
	log := &logtest.Recorder{}
	c := newClient(t)
	queue := newQueue(t, c, "")
	attrs := map[string]string{}
	for i := range 10 {
		attrs["k"+strconv.Itoa(i)] = "v"
	}
	if err := producer(t, c, queue, log).SendMessage(t.Context(), &Message{Body: "b", Attributes: attrs}); err != nil {
		t.Fatal(err)
	}
	if got := receive(t, c, queue); len(got) != 1 || !slices.Equal(slices.Sorted(maps.Keys(got[0].MessageAttributes)), slices.Sorted(maps.Keys(attrs))) {
		t.Errorf("got %+v", got)
	}
	if len(log.Entries(logger.WarningLevel)) != 1 {
		t.Errorf("got %s", log.Text())
	}
}

func bodies(n int) []*Message {
	out := make([]*Message, n)
	for i := range out {
		out[i] = &Message{Body: strconv.Itoa(i)}
	}
	return out
}

func TestSendBatch_Many(t *testing.T) {
	c := newClient(t)
	queue := newQueue(t, c, "")
	res, err := producer(t, c, queue, nil).SendBatch(t.Context(), bodies(25))
	if err != nil || res.SuccessCount != 25 || res.FailedCount != 0 || len(res.Failed) != 0 {
		t.Fatalf("got %+v, %v", res, err)
	}
	seen := map[string]bool{}
	for range 20 {
		for _, m := range receive(t, c, queue) {
			seen[*m.Body] = true
		}
		if len(seen) == 25 {
			return
		}
	}
	t.Errorf("only %d arrived", len(seen))
}

// fakeSender answers as told and keeps what it got.
type fakeSender struct {
	api
	batches [][]string
	fails   map[string]string // body to code
	broken  int               // the request that fails as a whole, from 1
}

func (f *fakeSender) SendMessageBatch(_ context.Context, in *awssqs.SendMessageBatchInput, _ ...func(*awssqs.Options)) (*awssqs.SendMessageBatchOutput, error) {
	out, batch := &awssqs.SendMessageBatchOutput{}, []string{}
	for _, e := range in.Entries {
		batch = append(batch, *e.MessageBody)
		if code := f.fails[*e.MessageBody]; code != "" {
			out.Failed = append(out.Failed, types.BatchResultErrorEntry{Id: e.Id, Code: &code, Message: aws.String("because")})
		} else {
			out.Successful = append(out.Successful, types.SendMessageBatchResultEntry{Id: e.Id})
		}
	}
	f.batches = append(f.batches, batch)
	if len(f.batches) == f.broken {
		return nil, &smithy.GenericAPIError{Code: "AccessDenied", Message: "no"}
	}
	return out, nil
}

func fakeProducer(f *fakeSender, queue string, log logger.Logger) *Producer {
	return newProducer(f, log, queue, "orders")
}

func TestSendBatch_Size(t *testing.T) {
	f := &fakeSender{}
	msgs := bodies(10)
	for _, m := range msgs {
		m.Body = strings.Repeat("x", 200_000)
	}
	if res, err := fakeProducer(f, "q", nil).SendBatch(t.Context(), msgs); err != nil || res.SuccessCount != 10 {
		t.Fatalf("got %+v, %v", res, err)
	}
	if len(f.batches) != 2 || len(f.batches[0]) != 5 {
		t.Errorf("got %d requests", len(f.batches))
	}
}

func TestSendBatch_Partial(t *testing.T) {
	f := &fakeSender{fails: map[string]string{"12": "InternalError"}}
	res, err := fakeProducer(f, "q", nil).SendBatch(t.Context(), bodies(25))
	if err == nil || res == nil || res.SuccessCount != 24 || res.FailedCount != 1 || !slices.Equal(res.Failed, []BatchFailure{{12, "InternalError", "because"}}) {
		t.Errorf("got %+v, %v", res, err)
	}
	if len(f.batches) != 3 {
		t.Errorf("got %d requests", len(f.batches))
	}
}

func fifoBodies(n int) []*Message {
	out := bodies(n)
	for _, m := range out {
		m.MessageGroupId = "g"
	}
	return out
}

func TestSendBatch_FIFOStops(t *testing.T) {
	f := &fakeSender{fails: map[string]string{"3": "InternalError"}}
	res, err := fakeProducer(f, "q.fifo", nil).SendBatch(t.Context(), fifoBodies(12))
	if err == nil || len(f.batches) != 1 || res.SuccessCount != 9 || res.FailedCount != 3 {
		t.Fatalf("got %+v, %v with %d requests", res, err, len(f.batches))
	}
	if res.Failed[0].Index != 3 || res.Failed[1].Index != 10 || res.Failed[1].Code != NotSent || res.Failed[2].Index != 11 {
		t.Errorf("got %+v", res.Failed)
	}
}

func TestSendBatch_RequestFails(t *testing.T) {
	f := &fakeSender{broken: 2}
	res, err := fakeProducer(f, "q", nil).SendBatch(t.Context(), bodies(25))
	var answer smithy.APIError
	if !errors.As(err, &answer) || len(f.batches) != 2 || res.SuccessCount != 10 || res.FailedCount != 15 {
		t.Fatalf("got %+v, %v", res, err)
	}
	if res.Failed[0] != (BatchFailure{10, "AccessDenied", "no"}) || res.Failed[14] != (BatchFailure{24, NotSent, ""}) {
		t.Errorf("got %+v", res.Failed)
	}
}

func TestSend_Invalid(t *testing.T) {
	f := &fakeSender{}
	big := strings.Repeat("x", maxBytes+1)
	eleven := map[string]string{}
	for i := range 11 {
		eleven[strconv.Itoa(i)] = "v"
	}
	for name, tc := range map[string]struct {
		queue string
		msg   *Message
	}{
		"nil":        {"q", nil},
		"empty":      {"q", &Message{}},
		"too big":    {"q", &Message{Body: big}},
		"attributes": {"q", &Message{Body: "b", Attributes: eleven}},
		"no group":   {"q.fifo", &Message{Body: "b"}},
	} {
		p := fakeProducer(f, tc.queue, nil)
		if err := p.SendMessage(t.Context(), tc.msg); err == nil { // the fake would panic
			t.Errorf("%s: it was sent", name)
		}
		msgs := fifoBodies(25)
		msgs[20] = tc.msg
		if res, err := p.SendBatch(t.Context(), msgs); err == nil || res != nil || !strings.Contains(err.Error(), "20") {
			t.Errorf("%s: got %+v, %v", name, res, err)
		}
	}
	if _, err := fakeProducer(f, "q", nil).SendBatch(t.Context(), nil); err == nil {
		t.Error("an empty batch was accepted")
	}
	if len(f.batches) != 0 {
		t.Error("something was sent")
	}
}

func TestSpans_WithoutTheBody(t *testing.T) {
	spans, log := record(t), &logtest.Recorder{}
	c := newClient(t)
	queue := newQueue(t, c, "")
	msg := &Message{Body: "hunter2", Attributes: map[string]string{"k": "hunter2"}}
	good, bad := producer(t, c, queue, log), producer(t, c, queue+"-missing", log)
	if err := good.SendMessage(t.Context(), msg); err != nil {
		t.Fatal(err)
	}
	err := bad.SendMessage(t.Context(), msg)
	_, batchErr := bad.SendBatch(t.Context(), []*Message{msg})
	got := spans.GetSpans()
	if err == nil || batchErr == nil || len(got) != 3 {
		t.Fatalf("got %v, %v, %d spans", err, batchErr, len(got))
	}
	attrs := map[string]string{}
	for _, a := range got[0].Attributes {
		attrs[string(a.Key)] = a.Value.String()
	}
	name := queue[strings.LastIndex(queue, "/")+1:]
	if got[0].Name != "send "+name || got[0].SpanKind != trace.SpanKindProducer || attrs["messaging.system"] != "aws_sqs" ||
		attrs["messaging.destination.name"] != name || attrs["messaging.message.id"] == "" || attrs["messaging.client.id"] != "orders" {
		t.Errorf("got %s %v", got[0].Name, attrs)
	}
	if got[0].Status.Code != codes.Unset || got[1].Status.Code != codes.Error || got[2].Status.Code != codes.Error {
		t.Errorf("got %+v", got)
	}
	if text := fmt.Sprintf("%v %v %s %+v", err, batchErr, log.Text(), got); strings.Contains(text, "hunter2") {
		t.Errorf("got %s", text)
	}
}
