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
// next request, with whatever else is done by then. It holds its slot until then.
func (c *Consumer) remove(ctx context.Context, l *lease) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if l.over {
		return
	}
	c.done = append(c.done, l)
	if !c.deleting {
		c.deleting = true
		c.wg.Go(func() {
			for batch := c.nextDone(); len(batch) > 0; batch = c.nextDone() {
				c.delete(ctx, batch)
			}
		})
	}
}

func (c *Consumer) nextDone() []*lease {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.done = slices.DeleteFunc(c.done, func(l *lease) bool { return l.over })
	n := min(len(c.done), maxBatch)
	batch := slices.Clone(c.done[:n])
	c.done = slices.Delete(c.done, 0, n)
	c.deleting = n > 0
	return batch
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
			<-c.slots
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
