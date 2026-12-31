package sqs

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awssqs "github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/juanMaAV92/go-utils/internal/awsclient"
)

// remove deletes a message at once if nothing is being deleted. If not it goes in the
// next request, with whatever else is done by then.
func (c *Consumer) remove(ctx context.Context, l *lease) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !l.over {
		c.done = append(c.done, l)
		c.flush(ctx)
	}
}

// flush makes the requests that do not have to wait: those that are full, and one that is
// not if there is no other. The caller has the lock.
func (c *Consumer) flush(ctx context.Context) {
	c.done = slices.DeleteFunc(c.done, func(l *lease) bool { return l.over })
	for len(c.done) >= maxBatch || len(c.done) > 0 && c.deletions == 0 {
		n := min(len(c.done), maxBatch)
		batch := slices.Clone(c.done[:n])
		c.done = slices.Delete(c.done, 0, n)
		for _, l := range batch {
			l.deleting = true
		}
		c.deletions++
		c.wg.Go(func() {
			c.delete(ctx, batch)
			c.mu.Lock()
			defer c.mu.Unlock()
			c.deletions--
			for _, l := range batch {
				l.deleting = false
			}
			c.flush(ctx)
		})
	}
}

func (c *Consumer) delete(ctx context.Context, batch []*lease) {
	entries := make([]types.DeleteMessageBatchRequestEntry, len(batch))
	for i, l := range batch {
		entries[i] = types.DeleteMessageBatchRequestEntry{Id: aws.String(strconv.Itoa(i)), ReceiptHandle: l.msg.ReceiptHandle}
	}
	// They are still being renewed, so this only limits a request without answer.
	request, cancel := context.WithTimeout(ctx, c.cfg.VisibilityTimeout)
	defer cancel()
	out, err := c.client.DeleteMessageBatch(request, &awssqs.DeleteMessageBatchInput{QueueUrl: &c.cfg.QueueURL, Entries: entries})
	if err != nil {
		c.warn(ctx, "sqs.delete", "the messages were not deleted yet", awsclient.Error("sqs: delete messages", err), "messages", len(batch))
		for _, l := range batch {
			c.removeLater(ctx, l)
		}
		return
	}
	c.mu.Lock()
	for _, done := range out.Successful {
		if i, err := strconv.Atoi(aws.ToString(done.Id)); err == nil && i >= 0 && i < len(batch) && !batch[i].over {
			c.forget(batch[i])
			<-c.hand
		}
	}
	c.mu.Unlock()
	c.eachFailure(out.Failed, batch, func(l *lease, f types.BatchResultErrorEntry) {
		if f.SenderFault {
			c.lose(ctx, l, ErrLeaseLost)
			return
		}
		c.warn(ctx, "sqs.delete", "a message was not deleted yet", errors.New(aws.ToString(f.Code)), "message_id", aws.ToString(l.msg.MessageId))
		c.removeLater(ctx, l)
	})
}

// removeLater tries again after a while, if the message is still ours.
func (c *Consumer) removeLater(ctx context.Context, l *lease) {
	time.AfterFunc(c.cfg.PollErrorBackoff, func() { c.remove(ctx, l) })
}
