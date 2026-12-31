package sqs

import (
	"context"
	"strconv"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awssqs "github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/aws-sdk-go-v2/service/sqs/types"
)

// fakeQueue is a queue in memory whose clock is the one of synctest.
type fakeQueue struct {
	api
	mu       sync.Mutex
	messages []*fakeMessage
	asked    []int32 // MaxNumberOfMessages of each request
	renewals int     // entries that extend the visibility
	returned []string
	batches  []int // entries of each request to delete
	arrived  chan struct{}

	onReceive func(ctx context.Context) error
	onRenew   func(ctx context.Context) error // the whole request fails
	onDelete  func(ctx context.Context, bodies []string) error
	reject    map[string]bool // bodies whose renewal is refused
	failOnce  map[string]bool // bodies whose deletion fails the first time
}

type fakeMessage struct {
	body    string
	count   int
	visible time.Time
}

func newFake(bodies ...string) *fakeQueue {
	f := &fakeQueue{arrived: make(chan struct{}, 1000), reject: map[string]bool{}, failOnce: map[string]bool{}}
	f.add(bodies...)
	return f
}

func (f *fakeQueue) add(bodies ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, b := range bodies {
		f.messages = append(f.messages, &fakeMessage{body: b})
	}
	f.arrived <- struct{}{}
}

func (f *fakeQueue) left() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []string{}
	for _, m := range f.messages {
		out = append(out, m.body)
	}
	return out
}

func (f *fakeQueue) count(read func(f *fakeQueue) int) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return read(f)
}

func (f *fakeQueue) take(in *awssqs.ReceiveMessageInput) []types.Message {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []types.Message
	for _, m := range f.messages {
		if len(out) == int(in.MaxNumberOfMessages) {
			break
		}
		if m.visible.After(time.Now()) {
			continue
		}
		m.count++
		m.visible = time.Now().Add(time.Duration(in.VisibilityTimeout) * time.Second)
		out = append(out, types.Message{
			Body: aws.String(m.body), MessageId: aws.String("id-" + m.body), ReceiptHandle: aws.String(m.body),
			Attributes: map[string]string{"ApproximateReceiveCount": strconv.Itoa(m.count)},
		})
	}
	return out
}

func (f *fakeQueue) ReceiveMessage(ctx context.Context, in *awssqs.ReceiveMessageInput, _ ...func(*awssqs.Options)) (*awssqs.ReceiveMessageOutput, error) {
	f.mu.Lock()
	f.asked = append(f.asked, in.MaxNumberOfMessages)
	f.mu.Unlock()
	if f.onReceive != nil {
		if err := f.onReceive(ctx); err != nil {
			return nil, err
		}
	}
	for end := time.Now().Add(time.Duration(in.WaitTimeSeconds) * time.Second); ; {
		if got := f.take(in); len(got) > 0 || !time.Now().Before(end) {
			return &awssqs.ReceiveMessageOutput{Messages: got}, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (f *fakeQueue) ChangeMessageVisibilityBatch(ctx context.Context, in *awssqs.ChangeMessageVisibilityBatchInput, _ ...func(*awssqs.Options)) (*awssqs.ChangeMessageVisibilityBatchOutput, error) {
	extends := in.Entries[0].VisibilityTimeout > 0
	if extends && f.onRenew != nil {
		if err := f.onRenew(ctx); err != nil {
			return nil, err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	out := &awssqs.ChangeMessageVisibilityBatchOutput{}
	for _, e := range in.Entries {
		if extends && f.reject[*e.ReceiptHandle] {
			out.Failed = append(out.Failed, types.BatchResultErrorEntry{Id: e.Id, Code: aws.String("ReceiptHandleIsInvalid"), SenderFault: true})
			continue
		}
		for _, m := range f.messages {
			if m.body == *e.ReceiptHandle {
				m.visible = time.Now().Add(time.Duration(e.VisibilityTimeout) * time.Second)
			}
		}
		if extends {
			f.renewals++
		} else {
			f.returned = append(f.returned, *e.ReceiptHandle)
		}
		out.Successful = append(out.Successful, types.ChangeMessageVisibilityBatchResultEntry{Id: e.Id})
	}
	return out, nil
}

func (f *fakeQueue) DeleteMessageBatch(ctx context.Context, in *awssqs.DeleteMessageBatchInput, _ ...func(*awssqs.Options)) (*awssqs.DeleteMessageBatchOutput, error) {
	bodies := []string{}
	for _, e := range in.Entries {
		bodies = append(bodies, *e.ReceiptHandle)
	}
	f.mu.Lock()
	f.batches = append(f.batches, len(bodies))
	f.mu.Unlock()
	if f.onDelete != nil {
		if err := f.onDelete(ctx, bodies); err != nil {
			return nil, err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	out := &awssqs.DeleteMessageBatchOutput{}
	for _, e := range in.Entries {
		if f.failOnce[*e.ReceiptHandle] {
			delete(f.failOnce, *e.ReceiptHandle)
			out.Failed = append(out.Failed, types.BatchResultErrorEntry{Id: e.Id, Code: aws.String("InternalError")})
			continue
		}
		for i, m := range f.messages {
			if m.body == *e.ReceiptHandle {
				f.messages = append(f.messages[:i:i], f.messages[i+1:]...)
				break
			}
		}
		out.Successful = append(out.Successful, types.DeleteMessageBatchResultEntry{Id: e.Id})
	}
	return out, nil
}
