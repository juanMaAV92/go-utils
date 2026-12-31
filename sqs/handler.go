package sqs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
)

// MessageProcessor processes the body of a message, without the envelope of SNS if it
// came through a topic. If it returns nil the message is deleted; if not, it arrives
// again when its visibility ends, until the queue gives up on it.
//
// A message may arrive more than once, so processing it twice must be harmless. ctx is
// cancelled when it is no longer worth going on: context.Cause says why.
type MessageProcessor interface {
	ProcessMessage(ctx context.Context, body []byte) error
}

// HandlerFunc is a function used as a MessageProcessor.
type HandlerFunc func(ctx context.Context, body []byte) error

// ProcessMessage calls f.
func (f HandlerFunc) ProcessMessage(ctx context.Context, body []byte) error { return f(ctx, body) }

// JSON decodes the body for fn. A body that is not valid is an error that does not show
// it: the message is not deleted, so it ends in the dead-letter queue, if there is one.
func JSON[T any](fn func(ctx context.Context, msg T) error) MessageProcessor {
	return HandlerFunc(func(ctx context.Context, body []byte) error {
		var msg T
		if err := json.Unmarshal(body, &msg); err != nil {
			text := fmt.Sprintf("sqs: the body is not a valid %s", reflect.TypeFor[T]())
			if wrong, ok := errors.AsType[*json.UnmarshalTypeError](err); ok {
				return fmt.Errorf("%s: wrong type at byte %d", text, wrong.Offset)
			}
			if wrong, ok := errors.AsType[*json.SyntaxError](err); ok {
				return fmt.Errorf("%s: wrong syntax at byte %d", text, wrong.Offset)
			}
			return errors.New(text)
		}
		return fn(ctx, msg)
	})
}

// Received is what is known of a message besides its body.
type Received struct {
	ID           string
	GroupID      string            // only in a FIFO queue
	Attributes   map[string]string // also those given to SNS
	ReceiveCount int               // 1 the first time
}

type receivedKey struct{}

// FromContext returns the message being processed, given the context of its handler.
func FromContext(ctx context.Context) (Received, bool) {
	r, ok := ctx.Value(receivedKey{}).(Received)
	return r, ok
}
