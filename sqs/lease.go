package sqs

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awssqs "github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/juanMaAV92/go-utils/internal/awsclient"
)

// Why the context of a handler is cancelled, as context.Cause returns it.
var (
	// ErrLeaseLost means that the message could not be kept, so another consumer may
	// already have it.
	ErrLeaseLost = errors.New("sqs: the message is no longer reserved")
	// ErrTooSlow means that MaxProcessingTime passed.
	ErrTooSlow = errors.New("sqs: the message took longer than MaxProcessingTime")
	// ErrShutdown means that ShutdownTimeout passed. Start also returns it.
	ErrShutdown = errors.New("sqs: the shutdown took longer than ShutdownTimeout")
)

// maxReserved is how long SQS lets a message be reserved since it was received, minus a
// margin for the clocks.
const maxReserved = maxVisibility - time.Minute

// lease is a message in hand, until it is deleted, fails or is lost; in this last case,
// until its handler returns. Consumer.mu guards what changes.
type lease struct {
	msg      types.Message
	received time.Time

	deadline time.Time // until when SQS hides it from others
	expiry   *time.Timer
	slow     *time.Timer
	running  bool                    // its handler has not returned
	deleting bool                    // there is a request to delete it in progress
	cancel   context.CancelCauseFunc // the one of its handler, once it starts
	lost     error                   // why it is no longer ours
	over     bool                    // neither renewed nor deleted any more
}

// hold starts to keep a message that has just been received.
func (c *Consumer) hold(ctx context.Context, msg types.Message) *lease {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := time.Now()
	l := &lease{msg: msg, received: now, deadline: now.Add(c.cfg.VisibilityTimeout), running: true}
	c.held[l] = struct{}{}
	l.expiry = time.AfterFunc(c.cfg.VisibilityTimeout, func() { c.expire(ctx, l) })
	l.slow = time.AfterFunc(c.cfg.MaxProcessingTime, func() { c.lose(ctx, l, ErrTooSlow) })
	return l
}

func (c *Consumer) expire(ctx context.Context, l *lease) {
	c.mu.Lock()
	left := time.Until(l.deadline)
	if left > 0 && !l.over { // it was renewed at the last moment
		l.expiry.Reset(left)
	}
	c.mu.Unlock()
	if left <= 0 {
		c.lose(ctx, l, ErrLeaseLost)
	}
}

// forget stops keeping a message. The caller has the lock.
func (c *Consumer) forget(l *lease) {
	l.over = true
	l.expiry.Stop()
	l.slow.Stop()
	delete(c.held, l)
}

// lose gives up on a message. If its handler is still running, it takes its slot until it returns.
func (c *Consumer) lose(ctx context.Context, l *lease, cause error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if l.over {
		return
	}
	c.forget(l)
	l.lost = cause
	if l.running {
		if l.cancel != nil {
			l.cancel(cause)
		}
		return
	}
	<-c.hand
	c.warn(ctx, "sqs.delete", "the message was processed but not deleted, so it will arrive again", cause, "message_id", aws.ToString(l.msg.MessageId))
}

// begin gives the lease the way to cancel its handler.
func (c *Consumer) begin(l *lease, cancel context.CancelCauseFunc) {
	c.mu.Lock()
	defer c.mu.Unlock()
	l.cancel = cancel
	switch {
	case l.lost != nil:
		cancel(l.lost)
	case c.stopping:
		cancel(ErrShutdown)
	}
}

// cancelAll cancels the handlers that are running, in a shutdown.
func (c *Consumer) cancelAll() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stopping = true
	for l := range c.held {
		if l.running && l.cancel != nil {
			l.cancel(ErrShutdown)
		}
	}
}

// abandon forgets what is still in hand, so that nothing goes on after Start.
func (c *Consumer) abandon() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for l := range c.held {
		c.forget(l)
	}
}

// giveBack lets others receive the messages at once.
func (c *Consumer) giveBack(ctx context.Context, msgs []types.Message) {
	ctx, cancel := context.WithTimeout(ctx, lastTimeout)
	defer cancel()
	entries := make([]types.ChangeMessageVisibilityBatchRequestEntry, len(msgs))
	for i, msg := range msgs {
		entries[i] = types.ChangeMessageVisibilityBatchRequestEntry{Id: aws.String(strconv.Itoa(i)), ReceiptHandle: msg.ReceiptHandle}
	}
	_, err := c.client.ChangeMessageVisibilityBatch(ctx, &awssqs.ChangeMessageVisibilityBatchInput{QueueUrl: &c.cfg.QueueURL, Entries: entries})
	if err != nil {
		c.warn(ctx, "sqs.give_back", "the messages will arrive again when their visibility ends", awsclient.Error("sqs: change visibility", err), "messages", len(msgs))
	}
}

// lostBy returns why the message was lost, or nil if it is still ours.
func (c *Consumer) lostBy(l *lease) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return l.lost
}

func (c *Consumer) isBeingDeleted(l *lease) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return l.deleting
}

// keep renews what is in hand until ctx ends.
func (c *Consumer) keep(ctx context.Context) {
	tick := time.NewTicker(c.cfg.VisibilityTimeout / 3)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		c.mu.Lock()
		all := make([]*lease, 0, len(c.held))
		for l := range c.held {
			all = append(all, l)
		}
		c.mu.Unlock()
		// Each request on its own, so that one without answer does not delay the rest,
		// nor the next try.
		for batch := range slices.Chunk(all, maxBatch) {
			c.wg.Go(func() { c.renew(ctx, batch) })
		}
	}
}

func (c *Consumer) renew(ctx context.Context, batch []*lease) {
	now := time.Now()
	until := make([]time.Time, len(batch))
	entries := make([]types.ChangeMessageVisibilityBatchRequestEntry, len(batch))
	limit := now.Add(c.cfg.VisibilityTimeout)
	c.mu.Lock()
	for i, l := range batch {
		visibility := min(c.cfg.VisibilityTimeout, l.received.Add(maxReserved).Sub(now)).Truncate(time.Second)
		until[i] = now.Add(visibility)
		entries[i] = types.ChangeMessageVisibilityBatchRequestEntry{
			Id: aws.String(strconv.Itoa(i)), ReceiptHandle: l.msg.ReceiptHandle, VisibilityTimeout: int32(visibility / time.Second),
		}
		if l.deadline.Before(limit) {
			limit = l.deadline
		}
	}
	c.mu.Unlock()
	request, cancel := context.WithDeadline(ctx, limit)
	defer cancel()
	out, err := c.client.ChangeMessageVisibilityBatch(request, &awssqs.ChangeMessageVisibilityBatchInput{QueueUrl: &c.cfg.QueueURL, Entries: entries})
	if err != nil {
		if ctx.Err() == nil {
			log := c.warn
			if code := awsclient.Code(err); strings.HasPrefix(code, "AccessDenied") {
				log = c.fail // it does not fix itself: any long message will be lost
			}
			log(ctx, "sqs.renew", "the messages in hand were not renewed", awsclient.Error("sqs: change visibility", err), "messages", len(batch))
		}
		return
	}
	c.mu.Lock()
	for _, done := range out.Successful {
		if i, err := strconv.Atoi(aws.ToString(done.Id)); err == nil && i >= 0 && i < len(batch) && !batch[i].over {
			batch[i].deadline = until[i]
			batch[i].expiry.Reset(time.Until(until[i]))
		}
	}
	c.mu.Unlock()
	c.eachFailure(out.Failed, batch, func(l *lease, f types.BatchResultErrorEntry) {
		if f.SenderFault {
			if !c.isBeingDeleted(l) { // if it is, that answer tells what happened
				c.lose(ctx, l, ErrLeaseLost)
			}
			return
		}
		c.warn(ctx, "sqs.renew", "a message was not renewed", errors.New(aws.ToString(f.Code)), "message_id", aws.ToString(l.msg.MessageId))
	})
}

// eachFailure calls fn with the message of each failure. The ids are positions in batch.
func (c *Consumer) eachFailure(failed []types.BatchResultErrorEntry, batch []*lease, fn func(l *lease, f types.BatchResultErrorEntry)) {
	for _, f := range failed {
		if i, err := strconv.Atoi(aws.ToString(f.Id)); err == nil && i >= 0 && i < len(batch) {
			fn(batch[i], f)
		}
	}
}
