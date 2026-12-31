package sqs

import (
	"context"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awssqs "github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/aws/smithy-go"
	"github.com/juanMaAV92/go-utils/internal/logtest"
	"github.com/juanMaAV92/go-utils/logger"
)

func silent(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }

func TestSilent_Receive(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, log := newFake("a"), &logtest.Recorder{}
		var requests atomic.Int32
		f.onReceive = func(ctx context.Context) error {
			if requests.Add(1) == 1 {
				return silent(ctx)
			}
			return nil
		}
		stop := start(t, f, "q", ConsumerConfig{}, log, func(context.Context, []byte) error { return nil })
		pause(time.Minute)
		if len(f.left()) != 0 || len(log.Entries(logger.ErrorLevel)) != 1 {
			t.Errorf("left %v, %s", f.left(), log.Text())
		}
		mustStop(t, stop)
	})
}

func TestSilent_Renew(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake("a")
		var open atomic.Int32
		f.onRenew = func(ctx context.Context) error {
			open.Add(1)
			defer open.Add(-1)
			return silent(ctx)
		}
		release := make(chan struct{})
		stop := start(t, f, "q", ConsumerConfig{WorkerPoolSize: 1}, nil, func(context.Context, []byte) error { <-release; return nil })
		pause(31 * time.Second)
		if n := open.Load(); n != 0 {
			t.Errorf("%d renewals go on after the message was lost", n)
		}
		f.onRenew = nil
		close(release)
		mustStop(t, stop)
	})
}

func TestSilent_Delete(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newFake("a")
		var requests atomic.Int32
		f.onDelete = func(ctx context.Context, _ []string) error {
			if requests.Add(1) == 1 {
				return silent(ctx)
			}
			return nil
		}
		var calls atomic.Int32
		stop := start(t, f, "q", ConsumerConfig{}, nil, func(context.Context, []byte) error { calls.Add(1); return nil })
		pause(time.Minute)
		if len(f.left()) != 0 || calls.Load() != 1 {
			t.Errorf("left %v, %d calls", f.left(), calls.Load())
		}
		mustStop(t, stop)
	})
}

// slowAnswer deletes at once but answers 3 s later. As AWS, it refuses to renew what is
// no longer there.
type slowAnswer struct{ *fakeQueue }

func (s slowAnswer) DeleteMessageBatch(ctx context.Context, in *awssqs.DeleteMessageBatchInput, opts ...func(*awssqs.Options)) (*awssqs.DeleteMessageBatchOutput, error) {
	out, err := s.fakeQueue.DeleteMessageBatch(ctx, in, opts...)
	time.Sleep(3 * time.Second)
	return out, err
}

func (s slowAnswer) ChangeMessageVisibilityBatch(ctx context.Context, in *awssqs.ChangeMessageVisibilityBatchInput, opts ...func(*awssqs.Options)) (*awssqs.ChangeMessageVisibilityBatchOutput, error) {
	if len(s.left()) > 0 {
		return s.fakeQueue.ChangeMessageVisibilityBatch(ctx, in, opts...)
	}
	return &awssqs.ChangeMessageVisibilityBatchOutput{Failed: []types.BatchResultErrorEntry{{
		Id: in.Entries[0].Id, Code: aws.String("ReceiptHandleIsInvalid"), SenderFault: true,
	}}}, nil
}

func TestLease_DeletedMeanwhile(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		log := &logtest.Recorder{}
		stop := start(t, slowAnswer{newFake("a")}, "q", ConsumerConfig{WorkerPoolSize: 1}, log, func(context.Context, []byte) error {
			time.Sleep(9 * time.Second) // the renewal is at 10 s
			return nil
		})
		pause(20 * time.Second)
		mustStop(t, stop)
		if got := log.Entries(logger.WarningLevel); len(got) != 0 {
			t.Errorf("it was deleted, but says %v", got)
		}
	})
}

func TestLease_WithoutPermission(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f, log := newFake("a"), &logtest.Recorder{}
		f.onRenew = func(context.Context) error { return &smithy.GenericAPIError{Code: "AccessDenied"} }
		stop := start(t, f, "q", ConsumerConfig{}, log, func(context.Context, []byte) error { time.Sleep(11 * time.Second); return nil })
		pause(15 * time.Second)
		mustStop(t, stop)
		if got := log.Entries(logger.ErrorLevel); len(got) != 1 {
			t.Errorf("got %s", log.Text())
		}
	})
}
