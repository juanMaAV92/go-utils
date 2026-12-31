package sqs

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	awssqs "github.com/aws/aws-sdk-go-v2/service/sqs"
)

func sendFIFO(t *testing.T, c *awssqs.Client, queue, group string, bodies ...string) {
	t.Helper()
	msgs := []*Message{}
	for _, b := range bodies {
		msgs = append(msgs, &Message{Body: b, MessageGroupId: group, MessageDeduplicationId: group + b})
	}
	if _, err := producer(t, c, queue, nil).SendBatch(t.Context(), msgs); err != nil {
		t.Fatal(err)
	}
}

func TestFIFO_FailureKeepsOrder(t *testing.T) {
	c := newClient(t)
	queue := newQueue(t, c, fifoSuffix)
	sendFIFO(t, c, queue, "a", "0", "1", "2", "3", "4")
	var mu sync.Mutex
	var got []string
	failed := false
	stop := start(t, c, queue, ConsumerConfig{VisibilityTimeout: 2 * time.Second, WaitTime: time.Second}, nil, func(ctx context.Context, body []byte) error {
		mu.Lock()
		defer mu.Unlock()
		if r, _ := FromContext(ctx); r.GroupID != "a" {
			t.Errorf("got %+v", r)
		}
		if !failed {
			failed = true
			return errBoom
		}
		got = append(got, string(body))
		return nil
	})
	defer func() { _ = stop() }()
	eventually(t, "all are processed", func() bool { mu.Lock(); defer mu.Unlock(); return len(got) >= 5 })
	mustStop(t, stop)
	if !slices.Equal(got, []string{"0", "1", "2", "3", "4"}) {
		t.Errorf("got %v", got)
	}
}

func TestFIFO_FailureDoesNotSpendOthersAttempts(t *testing.T) {
	c := newClient(t)
	dead := newQueue(t, c, fifoSuffix)
	queue := newQueue(t, c, fifoSuffix, "RedrivePolicy", fmt.Sprintf(`{"deadLetterTargetArn":"arn:aws:sqs:us-east-1:000000000000:%s","maxReceiveCount":"2"}`, queueName(dead)))
	sendFIFO(t, c, queue, "a", "0", "1", "2", "3", "4")
	var mu sync.Mutex
	counts := map[string]int{}
	stop := start(t, c, queue, ConsumerConfig{VisibilityTimeout: 2 * time.Second, WaitTime: time.Second}, nil, func(ctx context.Context, body []byte) error {
		r, _ := FromContext(ctx)
		mu.Lock()
		defer mu.Unlock()
		counts[string(body)] = r.ReceiveCount
		if string(body) == "0" {
			return errBoom
		}
		return nil
	})
	defer func() { _ = stop() }()
	eventually(t, "all are processed", func() bool { mu.Lock(); defer mu.Unlock(); return len(counts) == 5 })
	mustStop(t, stop)
	if want := map[string]int{"0": 2, "1": 1, "2": 1, "3": 1, "4": 1}; fmt.Sprint(counts) != fmt.Sprint(want) {
		t.Errorf("got %v", counts)
	}
	if msgs := receive(t, c, dead); len(msgs) != 1 || *msgs[0].Body != "0" {
		t.Errorf("the dead ones are %v", msgs)
	}
}

func TestFIFO_GroupsInParallel(t *testing.T) {
	c := newClient(t)
	queue := newQueue(t, c, fifoSuffix)
	sendFIFO(t, c, queue, "a", strings.Split("0123456789", "")...)
	sendFIFO(t, c, queue, "b", "x", "y", "z")
	hold := make(chan struct{})
	var mu sync.Mutex
	var got []string
	stop := start(t, c, queue, ConsumerConfig{WorkerPoolSize: 2, WaitTime: time.Second}, nil, func(_ context.Context, body []byte) error {
		if string(body) == "0" {
			<-hold
		}
		mu.Lock()
		defer mu.Unlock()
		got = append(got, string(body))
		return nil
	})
	defer func() { _ = stop() }()
	seen := func(n int) func() bool {
		return func() bool { mu.Lock(); defer mu.Unlock(); return len(got) >= n }
	}
	eventually(t, "b advances", seen(3))
	mu.Lock()
	if !slices.Equal(got, []string{"x", "y", "z"}) {
		t.Errorf("got %v", got)
	}
	mu.Unlock()
	close(hold)
	eventually(t, "a too", seen(13))
	mustStop(t, stop)
}

func TestFIFO_AsksForOne(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake("1", "2", "3")
		stop := start(t, f, "q.fifo", ConsumerConfig{}, nil, func(context.Context, []byte) error { return nil })
		pause(time.Second)
		mustStop(t, stop)
		if len(f.left()) != 0 || slices.Max(f.asked) != 1 {
			t.Errorf("asked %v, left %v", f.asked, f.left())
		}
	})
	_, err := newConsumer(newFake(), HandlerFunc(nil), nil, ConsumerConfig{QueueURL: "q.fifo", MaxMessages: 5}, "n")
	if err == nil || !strings.Contains(err.Error(), "MaxMessages") || !strings.Contains(err.Error(), "FIFO") {
		t.Errorf("got %v", err)
	}
	if _, err := newConsumer(newFake(), HandlerFunc(nil), nil, ConsumerConfig{QueueURL: "q.fifo", MaxMessages: 1}, "n"); err != nil {
		t.Error(err)
	}
}

// receiver answers the first request when it is told to, even if ctx has ended.
type receiver struct {
	*fakeQueue
	answer chan struct{}
}

func (r *receiver) ReceiveMessage(_ context.Context, in *awssqs.ReceiveMessageInput, _ ...func(*awssqs.Options)) (*awssqs.ReceiveMessageOutput, error) {
	<-r.answer
	return &awssqs.ReceiveMessageOutput{Messages: r.take(in)}, nil
}
