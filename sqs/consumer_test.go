package sqs

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awssns "github.com/aws/aws-sdk-go-v2/service/sns"
	snstypes "github.com/aws/aws-sdk-go-v2/service/sns/types"
	awssqs "github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/juanMaAV92/go-utils/internal/awsclient"
	"github.com/juanMaAV92/go-utils/internal/awstest"
	"github.com/juanMaAV92/go-utils/internal/logtest"
	"github.com/juanMaAV92/go-utils/logger"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

var errBoom = errors.New("boom")

// start runs a consumer until stop, which returns what Start returned.
func start(t *testing.T, client api, queue string, cfg ConsumerConfig, log logger.Logger, fn HandlerFunc) (stop func() error) {
	t.Helper()
	cfg.QueueURL = queue
	c, err := newConsumer(client, fn, log, cfg, "orders")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- c.Start(ctx) }()
	return sync.OnceValue(func() error { cancel(); return <-done })
}

func mustStop(t *testing.T, stop func() error) {
	t.Helper()
	if err := stop(); err != nil {
		t.Errorf("stop: %v", err)
	}
}

// pause lets time go by in synctest, and then everything that was due.
func pause(d time.Duration) {
	time.Sleep(d)
	synctest.Wait()
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("it never happened: %s", what)
}

func TestConsumer_Panic(t *testing.T) {
	c := newClient(t)
	queue := newQueue(t, c, "")
	log := &logtest.Recorder{}
	var mu sync.Mutex
	got := map[string][]int{}
	stop := start(t, c, queue, ConsumerConfig{VisibilityTimeout: 2 * time.Second, WaitTime: time.Second, WorkerPoolSize: 1}, log, func(ctx context.Context, body []byte) error {
		r, _ := FromContext(ctx)
		mu.Lock()
		got[string(body)] = append(got[string(body)], r.ReceiveCount)
		first := string(body) == "bad" && len(got["bad"]) == 1
		mu.Unlock()
		if first {
			panic("oops")
		}
		return nil
	})
	defer func() { _ = stop() }()
	p := producer(t, c, queue, nil)
	for _, body := range []string{"bad", "good"} {
		if err := p.SendMessage(t.Context(), &Message{Body: body}); err != nil {
			t.Fatal(err)
		}
	}
	eventually(t, "both are processed", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(got["bad"]) == 2 && len(got["good"]) == 1
	})
	mustStop(t, stop)
	if !slices.Equal(got["bad"], []int{1, 2}) {
		t.Errorf("got %v", got)
	}
	entries := log.Entries(logger.ErrorLevel)
	if len(entries) != 1 || !strings.Contains(fmt.Sprint(entries[0].Fields["stack"]), "consumer_test.go") {
		t.Errorf("got %s", log.Text())
	}
}

func TestConsumer_SlowIsNotRepeated(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	queue := newQueue(t, c, "")
	var calls atomic.Int32
	finished := make(chan struct{})
	stop := start(t, c, queue, ConsumerConfig{VisibilityTimeout: 6 * time.Second, WaitTime: time.Second}, nil, func(ctx context.Context, _ []byte) error {
		if calls.Add(1) > 1 {
			return nil
		}
		defer close(finished)
		select {
		case <-time.After(14 * time.Second):
			return nil
		case <-ctx.Done():
			return context.Cause(ctx)
		}
	})
	defer func() { _ = stop() }()
	if err := producer(t, c, queue, nil).SendMessage(t.Context(), &Message{Body: "slow"}); err != nil {
		t.Fatal(err)
	}
	<-finished
	mustStop(t, stop)
	attrs, err := c.GetQueueAttributes(t.Context(), &awssqs.GetQueueAttributesInput{QueueUrl: &queue, AttributeNames: []types.QueueAttributeName{"All"}})
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 1 || attrs.Attributes["ApproximateNumberOfMessages"] != "0" || attrs.Attributes["ApproximateNumberOfMessagesNotVisible"] != "0" {
		t.Errorf("%d deliveries, %v", calls.Load(), attrs.Attributes)
	}
}

func TestConsumer_OnlyWhatItCanHandle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake("1", "2", "3", "4", "5")
		next := make(chan struct{})
		var now, most atomic.Int32
		stop := start(t, f, "q", ConsumerConfig{WorkerPoolSize: 3}, nil, func(context.Context, []byte) error {
			most.Store(max(most.Load(), now.Add(1)))
			<-next
			now.Add(-1)
			return nil
		})
		pause(time.Minute) // longer than the visibility
		if f.count(func(f *fakeQueue) int { return len(f.asked) }) != 1 || f.asked[0] != 3 || now.Load() != 3 {
			t.Errorf("it asked for %v with %d in hand", f.asked, now.Load())
		}
		next <- struct{}{}
		pause(time.Second)
		if last := f.asked[len(f.asked)-1]; last != 1 || now.Load() != 3 {
			t.Errorf("it asked for %v with %d in hand", f.asked, now.Load())
		}
		close(next)
		pause(time.Second)
		mustStop(t, stop)
		if left := f.left(); len(left) != 0 || most.Load() != 3 {
			t.Errorf("left %v, at most %d", left, most.Load())
		}
	})
}

func TestConsumer_HandlerFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, log := newFake("bad"), &logtest.Recorder{}
		var times []time.Duration
		begin := time.Now()
		// With 30 s it would come back at the very moment of a renewal, which would be right.
		stop := start(t, f, "q", ConsumerConfig{WorkerPoolSize: 1, VisibilityTimeout: 31 * time.Second}, log, func(_ context.Context, body []byte) error {
			if string(body) == "good" {
				return nil
			}
			times = append(times, time.Since(begin))
			return errBoom
		})
		pause(time.Second)
		f.add("good") // the only slot is free again
		pause(time.Second)
		if left := f.left(); !slices.Equal(left, []string{"bad"}) {
			t.Errorf("left %v", left)
		}
		pause(70 * time.Second)
		mustStop(t, stop)
		if len(times) != 3 || times[1] < 31*time.Second || times[1] > 32*time.Second {
			t.Errorf("tried at %v", times)
		}
		if f.renewals != 0 || len(f.returned) != 0 || len(f.left()) != 1 || len(log.Entries(logger.ErrorLevel)) != 3 {
			t.Errorf("%d renewals, returned %v, left %v, %s", f.renewals, f.returned, f.left(), log.Text())
		}
	})
}

func TestLease_RenewsWaitingForDelete(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake("a")
		release := make(chan struct{})
		f.onDelete = func(context.Context, []string) error { <-release; return nil }
		var calls atomic.Int32
		stop := start(t, f, "q", ConsumerConfig{VisibilityTimeout: 6 * time.Second}, nil, func(context.Context, []byte) error { calls.Add(1); return nil })
		pause(5 * time.Second)
		if got := f.count(func(f *fakeQueue) int { return f.renewals }); got != 2 {
			t.Errorf("got %d renewals", got)
		}
		close(release)
		pause(time.Second)
		mustStop(t, stop)
		if calls.Load() != 1 || len(f.left()) != 0 {
			t.Errorf("%d calls, left %v", calls.Load(), f.left())
		}
	})
}

func TestLease_Lost(t *testing.T) {
	for name, tc := range map[string]struct {
		prepare func(f *fakeQueue)
		at      time.Duration // when the handler is cancelled, with a visibility of 6 s
	}{
		"AWS fails":      {func(f *fakeQueue) { f.onRenew = func(context.Context) error { return errBoom } }, 6 * time.Second},
		"AWS is silent":  {func(f *fakeQueue) { f.onRenew = func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() } }, 6 * time.Second},
		"it is not ours": {func(f *fakeQueue) { f.reject["a"] = true }, 2 * time.Second},
		"fails afterwards": {func(f *fakeQueue) {
			n := 0
			f.onRenew = func(context.Context) error {
				n++
				if n > 2 {
					return errBoom
				}
				return nil
			}
		}, 10 * time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f, log := newFake("a"), &logtest.Recorder{}
				tc.prepare(f)
				var cause error
				var at time.Duration
				begin := time.Now()
				release := make(chan struct{})
				stop := start(t, f, "q", ConsumerConfig{VisibilityTimeout: 6 * time.Second, WorkerPoolSize: 1}, log, func(ctx context.Context, _ []byte) error {
					<-ctx.Done()
					cause, at = context.Cause(ctx), time.Since(begin)
					<-release
					return nil // it finished anyway, but somebody else may have the message
				})
				pause(20 * time.Second)
				if !errors.Is(cause, ErrLeaseLost) || at != tc.at {
					t.Errorf("got %v at %s", cause, at)
				}
				if len(f.asked) != 1 {
					t.Error("the slot was free although the handler was still running")
				}
				if len(f.batches) != 0 {
					t.Error("it was deleted")
				}
				f.mu.Lock()
				f.messages = nil
				f.mu.Unlock()
				close(release)
				pause(time.Second)
				mustStop(t, stop)
				if len(f.batches) != 0 || len(f.asked) < 2 {
					t.Errorf("deleted %v, asked %v", f.batches, f.asked)
				}
				if !strings.Contains(log.Text(), ErrLeaseLost.Error()) {
					t.Errorf("got %s", log.Text())
				}
			})
		})
	}
}

func TestLease_OneFailureIsNotEnough(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake("a")
		n := 0
		f.onRenew = func(context.Context) error {
			if n++; n%2 == 1 {
				return errBoom
			}
			return nil
		}
		var calls atomic.Int32
		stop := start(t, f, "q", ConsumerConfig{VisibilityTimeout: 6 * time.Second}, nil, func(ctx context.Context, _ []byte) error {
			calls.Add(1)
			time.Sleep(time.Minute)
			return ctx.Err()
		})
		pause(61 * time.Second)
		mustStop(t, stop)
		if calls.Load() != 1 || len(f.left()) != 0 {
			t.Errorf("%d calls, left %v", calls.Load(), f.left())
		}
	})
}

func TestLease_TooSlow(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake("a")
		var cause error
		var at time.Duration
		begin := time.Now()
		release := make(chan struct{})
		stop := start(t, f, "q", ConsumerConfig{WorkerPoolSize: 1}, nil, func(ctx context.Context, _ []byte) error {
			<-ctx.Done()
			cause, at = context.Cause(ctx), time.Since(begin)
			<-release
			return nil
		})
		pause(10*time.Minute + time.Second)
		renewals := f.count(func(f *fakeQueue) int { return f.renewals })
		if !errors.Is(cause, ErrTooSlow) || at != 10*time.Minute || renewals < 58 {
			t.Errorf("got %v at %s after %d renewals", cause, at, renewals)
		}
		pause(5 * time.Minute)
		if got := f.count(func(f *fakeQueue) int { return f.renewals }); got != renewals {
			t.Errorf("it was renewed %d times more", got-renewals)
		}
		f.mu.Lock()
		f.messages = nil
		f.mu.Unlock()
		close(release)
		pause(time.Second)
		mustStop(t, stop)
		if len(f.batches) != 0 {
			t.Error("it was deleted")
		}
	})
}

func TestDeleter_Batches(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		names := []string{}
		for i := range 13 {
			names = append(names, strconv.Itoa(i))
		}
		f := newFake(names...)
		f.failOnce["7"] = true
		release := make(chan struct{})
		f.onDelete = func(_ context.Context, bodies []string) error {
			if len(bodies) == 1 && bodies[0] == "0" {
				<-release
			}
			return nil
		}
		var calls atomic.Int32
		stop := start(t, f, "q", ConsumerConfig{WorkerPoolSize: 20}, nil, func(_ context.Context, body []byte) error {
			calls.Add(1)
			n, _ := strconv.Atoi(string(body))
			time.Sleep(time.Duration(n) * time.Millisecond)
			return nil
		})
		pause(time.Second)
		close(release)
		pause(5 * time.Second)
		mustStop(t, stop)
		// 0 alone, ten while it waits, the other two, and 7 once more.
		if sum := len(f.batches); sum != 4 || f.batches[0] != 1 || f.batches[1] != 10 || calls.Load() != 13 || len(f.left()) != 0 {
			t.Errorf("batches %v, %d calls, left %v", f.batches, calls.Load(), f.left())
		}
	})
}

func TestConsumer_Goexit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, log := newFake("a"), &logtest.Recorder{}
		stop := start(t, f, "q", ConsumerConfig{WorkerPoolSize: 1}, log, func(context.Context, []byte) error {
			runtime.Goexit()
			return nil
		})
		pause(time.Second)
		mustStop(t, stop)
		if len(f.left()) != 1 || len(log.Entries(logger.ErrorLevel)) != 1 {
			t.Errorf("left %v, %s", f.left(), log.Text())
		}
	})
}

func TestJSON(t *testing.T) {
	type order struct {
		ID   int
		Born time.Time
	}
	var got order
	h := JSON(func(_ context.Context, o order) error { got = o; return errBoom })
	if err := h.ProcessMessage(t.Context(), []byte(`{"ID":7}`)); !errors.Is(err, errBoom) || got.ID != 7 {
		t.Errorf("got %+v, %v", got, err)
	}
	for _, body := range []string{`{"Born":"hunter2"}`, `hunter2`, ``} {
		err := h.ProcessMessage(t.Context(), []byte(body))
		if err == nil || errors.Is(err, errBoom) || strings.Contains(err.Error(), "hunter2") || !strings.Contains(err.Error(), "sqs.order") {
			t.Errorf("%s: got %v", body, err)
		}
	}
}

func TestEnvelope(t *testing.T) {
	const wrapped = `{"Type":"Notification","TopicArn":"arn:t","Message":"{\"id\":1}","MessageAttributes":{"a":{"Type":"String","Value":"x"},"b":{"Type":"Binary","Value":"aGk="}}}`
	message := func(body string) types.Message {
		return types.Message{Body: &body, MessageAttributes: map[string]types.MessageAttributeValue{
			"own": {StringValue: aws.String("1")}, "raw": {BinaryValue: []byte("hi")},
		}}
	}
	body, attrs := open(message(wrapped))
	if string(body) != `{"id":1}` || attrs["a"] != "x" || attrs["b"] != "hi" || attrs["own"] != "1" || attrs["raw"] != "hi" {
		t.Errorf("got %s, %v", body, attrs)
	}
	for _, same := range []string{
		`{"id":1}`, `not json "Notification" "TopicArn"`, `{"Type":"Other","TopicArn":"arn:t","Message":"x","n":"Notification"}`,
		`{"Type":"Notification","Message":"x","n":"TopicArn"}`, `{"Type":"Notification","TopicArn":"arn:t"}`,
	} {
		if body, attrs := open(message(same)); string(body) != same || len(attrs) != 2 {
			t.Errorf("got %s, %v", body, attrs)
		}
	}
}

func TestConsumer_Trace(t *testing.T) {
	spans := record(t)
	c := newClient(t)
	queue := newQueue(t, c, "")
	got := make(chan trace.SpanContext, 2)
	stop := start(t, c, queue, ConsumerConfig{WaitTime: time.Second}, nil, func(ctx context.Context, _ []byte) error {
		got <- trace.SpanContextFromContext(ctx)
		return nil
	})
	defer func() { _ = stop() }()
	if err := producer(t, c, queue, nil).SendMessage(t.Context(), &Message{Body: "a"}); err != nil {
		t.Fatal(err)
	}
	inside := <-got
	mustStop(t, stop)
	sent, received := tracetestByName(t, spans.GetSpans(), "send "), tracetestByName(t, spans.GetSpans(), "process ")
	if received.Parent.SpanID() != sent.SpanContext.SpanID() || inside.SpanID() != received.SpanContext.SpanID() || received.SpanKind != trace.SpanKindConsumer {
		t.Errorf("got %+v and %+v", sent, received)
	}
}

func TestConsumer_SNS(t *testing.T) {
	record(t)
	c := newClient(t)
	queue := newQueue(t, c, "")
	cfg, err := awsclient.Load(t.Context(), "us-east-1")
	if err != nil {
		t.Fatal(err)
	}
	topics := awssns.NewFromConfig(cfg, func(o *awssns.Options) { o.BaseEndpoint = aws.String(awstest.Endpoint(t)) })
	topic, err := topics.CreateTopic(t.Context(), &awssns.CreateTopicInput{Name: aws.String(awstest.Name(t))})
	if err != nil {
		t.Fatal(err)
	}
	arn := "arn:aws:sqs:us-east-1:000000000000:" + queueName(queue)
	if _, err := topics.Subscribe(t.Context(), &awssns.SubscribeInput{TopicArn: topic.TopicArn, Protocol: aws.String("sqs"), Endpoint: &arn}); err != nil {
		t.Fatal(err)
	}
	type delivery struct {
		body string
		r    Received
		span trace.SpanContext
	}
	got := make(chan delivery, 1)
	stop := start(t, c, queue, ConsumerConfig{WaitTime: time.Second}, nil, func(ctx context.Context, body []byte) error {
		r, _ := FromContext(ctx)
		got <- delivery{string(body), r, trace.SpanContextFromContext(ctx)}
		return nil
	})
	defer func() { _ = stop() }()
	const id = "0af7651916cd43dd8448eb211c80319c"
	if _, err := topics.Publish(t.Context(), &awssns.PublishInput{TopicArn: topic.TopicArn, Message: aws.String("hello"), MessageAttributes: snsAttributes(map[string]string{
		"kind": "a", "traceparent": "00-" + id + "-b7ad6b7169203331-01",
	})}); err != nil {
		t.Fatal(err)
	}
	d := <-got
	mustStop(t, stop)
	if d.body != "hello" || d.r.Attributes["kind"] != "a" || d.r.ReceiveCount != 1 || d.r.ID == "" || d.span.TraceID().String() != id {
		t.Errorf("got %+v", d)
	}
}

func tracetestByName(t *testing.T, spans tracetest.SpanStubs, prefix string) tracetest.SpanStub {
	t.Helper()
	for _, s := range spans {
		if strings.HasPrefix(s.Name, prefix) {
			return s
		}
	}
	t.Fatalf("no span %q", prefix)
	return tracetest.SpanStub{}
}

func snsAttributes(attrs map[string]string) map[string]snstypes.MessageAttributeValue {
	out := map[string]snstypes.MessageAttributeValue{}
	for k, v := range attrs {
		out[k] = snstypes.MessageAttributeValue{DataType: aws.String("String"), StringValue: &v}
	}
	return out
}

func TestFromContext(t *testing.T) {
	if _, ok := FromContext(t.Context()); ok {
		t.Error("there is no message")
	}
}

func TestConsumerConfig(t *testing.T) {
	_, err := ConsumerConfigFromEnv("ORDER_SQS")
	if err == nil || !strings.Contains(err.Error(), "ORDER_SQS_QUEUE_URL") {
		t.Errorf("got %v", err)
	}
	t.Setenv("ORDER_SQS_QUEUE_URL", "q")
	cfg, err := ConsumerConfigFromEnv("ORDER_SQS")
	want := ConsumerConfig{"q", 0, 20 * time.Second, 30 * time.Second, 10 * time.Minute, 10, time.Second, 30 * time.Second}
	if err != nil || cfg != want {
		t.Errorf("got %+v, %v", cfg, err)
	}
	byHand, err := newConsumer(newFake(), HandlerFunc(nil), nil, ConsumerConfig{QueueURL: "q"}, "n")
	if want.MaxMessages = 10; err != nil || byHand.cfg != want {
		t.Errorf("got %+v, %v", byHand, err)
	}
	t.Setenv("ORDER_SQS_WAIT_TIME_SECONDS", "5")
	t.Setenv("ORDER_SQS_VISIBILITY_TIMEOUT", "30")
	if _, err = ConsumerConfigFromEnv("ORDER_SQS"); err == nil || !strings.Contains(err.Error(), "WAIT_TIME_SECONDS") || !strings.Contains(err.Error(), "VISIBILITY_TIMEOUT") {
		t.Errorf("got %v", err)
	}
}

func TestConsumerConfig_Rejects(t *testing.T) {
	for field, change := range map[string]func(*ConsumerConfig){
		"QueueURL":           func(c *ConsumerConfig) { c.QueueURL = "" },
		"MaxMessages":        func(c *ConsumerConfig) { c.MaxMessages = 11 },
		"WaitTime":           func(c *ConsumerConfig) { c.WaitTime = 21 * time.Second },
		"WaitTime ":          func(c *ConsumerConfig) { c.WaitTime = 1500 * time.Millisecond },
		"VisibilityTimeout":  func(c *ConsumerConfig) { c.VisibilityTimeout = time.Second },
		"VisibilityTimeout ": func(c *ConsumerConfig) { c.VisibilityTimeout = 13 * time.Hour },
		"MaxProcessingTime":  func(c *ConsumerConfig) { c.MaxProcessingTime = 12 * time.Hour },
		"WorkerPoolSize":     func(c *ConsumerConfig) { c.WorkerPoolSize = -1 },
		"PollErrorBackoff":   func(c *ConsumerConfig) { c.PollErrorBackoff = -1 },
		"ShutdownTimeout":    func(c *ConsumerConfig) { c.ShutdownTimeout = -1 },
	} {
		cfg := ConsumerConfig{QueueURL: "q"}
		change(&cfg)
		if _, err := newConsumer(newFake(), HandlerFunc(nil), nil, cfg, "n"); err == nil || !strings.Contains(err.Error(), strings.TrimSpace(field)) {
			t.Errorf("%s: got %v", field, err)
		}
	}
	_, err := newConsumer(newFake(), HandlerFunc(nil), nil, ConsumerConfig{MaxMessages: 11, WorkerPoolSize: -1}, "n")
	for _, field := range []string{"QueueURL", "MaxMessages", "WorkerPoolSize"} {
		if !strings.Contains(err.Error(), field) {
			t.Errorf("%s is missing: %v", field, err)
		}
	}
	client, handler := awssqs.New(awssqs.Options{}), HandlerFunc(nil)
	for name, err := range map[string]error{
		"client":  second(NewConsumer(nil, handler, nil, ConsumerConfig{QueueURL: "q"}, "n")),
		"handler": second(NewConsumer(client, nil, nil, ConsumerConfig{QueueURL: "q"}, "n")),
		"name":    second(NewConsumer(client, handler, nil, ConsumerConfig{QueueURL: "q"}, "")),
	} {
		if err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func TestConsumer_BodyNotLogged(t *testing.T) {
	spans := record(t)
	log := &logtest.Recorder{}
	synctest.Test(t, func(t *testing.T) {
		stop := start(t, newFake("hunter2"), "q", ConsumerConfig{}, log, func(context.Context, []byte) error { return nil })
		pause(time.Second)
		mustStop(t, stop)
	})
	// The fake uses the body as the id, which is shown.
	if text := strings.ReplaceAll(fmt.Sprintf("%s %+v", log.Text(), spans.GetSpans()), "id-hunter2", ""); strings.Contains(text, "hunter2") {
		t.Errorf("got %s", text)
	}
}
