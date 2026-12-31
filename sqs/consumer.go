package sqs

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awssqs "github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/aws-sdk-go-v2/service/sqs/types"
	"github.com/juanMaAV92/go-utils/env"
	"github.com/juanMaAV92/go-utils/internal/awsclient"
	"github.com/juanMaAV92/go-utils/internal/msgattr"
	"github.com/juanMaAV92/go-utils/logger"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	semconv "go.opentelemetry.io/otel/semconv/v1.34.0"
	"go.opentelemetry.io/otel/trace"
)

const (
	maxWait       = 20 * time.Second
	minVisibility = 2 * time.Second
	maxVisibility = 12 * time.Hour // also the most a message can be reserved in all
	maxProcessing = 11 * time.Hour
	// answerTimeout is how long an answer may take after WaitTime.
	answerTimeout = 30 * time.Second
	// lastTimeout is what a handler has to return after it is cancelled in a shutdown.
	lastTimeout = 5 * time.Second
	// maxReceivers is how many requests for messages there are at once, at most.
	maxReceivers = 10
	// minDeleting is how many processed messages can wait to be deleted, or as many as
	// WorkerPoolSize if it is greater.
	minDeleting = 50
)

// ConsumerConfig says what to receive and how. The zero value of a field is its default.
type ConsumerConfig struct {
	QueueURL string `env:"QUEUE_URL,required"`
	// MaxMessages is the most that each request asks for, up to 10, which is the default.
	// In a FIFO queue it is always 1: with more, SQS fills an answer with messages of the
	// same group, and if the first one fails the rest lose an attempt without being tried.
	MaxMessages int `env:"MAX_MESSAGES" default:"0"`
	// WaitTime is how long a request waits for messages, from 1 s to 20 s.
	WaitTime time.Duration `env:"WAIT_TIME" default:"20s"`
	// VisibilityTimeout is how long a message is hidden from others, from 2 s to 12 h. It
	// is renewed while the message is processed, so it does not have to cover that: it is
	// how long a message takes to arrive again if it fails or this process dies.
	VisibilityTimeout time.Duration `env:"VISIBILITY_TIMEOUT" default:"30s"`
	// MaxProcessingTime is when a message is given up on, up to 11 h.
	MaxProcessingTime time.Duration `env:"MAX_PROCESSING_TIME" default:"10m"`
	// WorkerPoolSize is how many messages are processed at the same time.
	WorkerPoolSize int `env:"WORKER_POOL_SIZE" default:"10"`
	// PollErrorBackoff is the wait before trying again what AWS did not do.
	PollErrorBackoff time.Duration `env:"POLL_ERROR_BACKOFF" default:"1s"`
	// ShutdownTimeout is how long what was started has to finish. Then it is cancelled, and
	// has 5 s more.
	ShutdownTimeout time.Duration `env:"SHUTDOWN_TIMEOUT" default:"30s"`
}

// ConsumerConfigFromEnv reads a ConsumerConfig from the environment: with "SQS", from
// SQS_QUEUE_URL, SQS_WAIT_TIME and so on. The times have a unit, such as "20s".
func ConsumerConfigFromEnv(prefix string) (ConsumerConfig, error) {
	cfg, err := env.Load[ConsumerConfig](env.WithPrefix(prefix))
	old := "WAIT_TIME_SECONDS"
	if prefix != "" {
		old = prefix + "_" + old
	}
	if _, ok := os.LookupEnv(old); ok {
		err = errors.Join(err, fmt.Errorf("sqs: %s is no longer read: use WAIT_TIME, with a unit", old))
	}
	if err != nil {
		return ConsumerConfig{}, err
	}
	return cfg, nil
}

func (cfg ConsumerConfig) withDefaults() (ConsumerConfig, error) {
	fifo := strings.HasSuffix(cfg.QueueURL, fifoSuffix)
	if fifo {
		cfg.MaxMessages = orDefault(cfg.MaxMessages, 1)
	}
	cfg.MaxMessages = orDefault(cfg.MaxMessages, maxBatch)
	cfg.WaitTime = orDefault(cfg.WaitTime, maxWait)
	cfg.VisibilityTimeout = orDefault(cfg.VisibilityTimeout, 30*time.Second)
	cfg.MaxProcessingTime = orDefault(cfg.MaxProcessingTime, 10*time.Minute)
	cfg.WorkerPoolSize = orDefault(cfg.WorkerPoolSize, 10)
	cfg.PollErrorBackoff = orDefault(cfg.PollErrorBackoff, time.Second)
	cfg.ShutdownTimeout = orDefault(cfg.ShutdownTimeout, 30*time.Second)
	var errs []error
	check := func(ok bool, text string) {
		if !ok {
			errs = append(errs, errors.New("sqs: "+text))
		}
	}
	seconds := func(d, least, most time.Duration) bool { return d >= least && d <= most && d%time.Second == 0 }
	check(cfg.QueueURL != "", "QueueURL is required")
	check(cfg.MaxMessages >= 1 && cfg.MaxMessages <= maxBatch, "MaxMessages must be from 1 to 10")
	check(!fifo || cfg.MaxMessages <= 1, "MaxMessages must be 1 in a FIFO queue")
	check(seconds(cfg.WaitTime, time.Second, maxWait), "WaitTime must be from 1s to 20s, in whole seconds")
	check(seconds(cfg.VisibilityTimeout, minVisibility, maxVisibility), "VisibilityTimeout must be from 2s to 12h, in whole seconds")
	check(cfg.MaxProcessingTime > 0 && cfg.MaxProcessingTime <= maxProcessing, "MaxProcessingTime must be up to 11h")
	check(cfg.WorkerPoolSize > 0, "WorkerPoolSize must be positive")
	check(cfg.PollErrorBackoff > 0, "PollErrorBackoff must be positive")
	check(cfg.ShutdownTimeout > 0, "ShutdownTimeout must be positive")
	return cfg, errors.Join(errs...)
}

func orDefault[T comparable](value, def T) T {
	var zero T
	if value == zero {
		return def
	}
	return value
}

// Consumer receives the messages of one queue and processes them.
type Consumer struct {
	client    api
	processor MessageProcessor
	log       logger.Logger
	cfg       ConsumerConfig
	name      string
	calls     awsclient.Client
	started   atomic.Bool

	slots chan struct{}  // one for each handler that runs
	hand  chan struct{}  // one for each message in hand, also those being deleted
	wg    sync.WaitGroup // what runs besides the handlers

	mu        sync.Mutex
	held      map[*lease]struct{} // what is renewed
	done      []*lease            // processed, waiting to be deleted
	deletions int                 // requests in progress
	receivers int                 // those that help the first one
	stopping  bool                // ShutdownTimeout passed
}

// NewConsumer creates a Consumer. name identifies it in logs and traces. log is optional,
// but without it nobody knows of a message that fails.
func NewConsumer(client *awssqs.Client, p MessageProcessor, log logger.Logger, cfg ConsumerConfig, name string) (*Consumer, error) {
	switch {
	case client == nil:
		return nil, errors.New("sqs: the client is required")
	case p == nil:
		return nil, errors.New("sqs: the handler is required")
	case name == "":
		return nil, errors.New("sqs: the name is required")
	}
	return newConsumer(client, p, log, cfg, name)
}

func newConsumer(client api, p MessageProcessor, log logger.Logger, cfg ConsumerConfig, name string) (*Consumer, error) {
	cfg, err := cfg.withDefaults()
	if err != nil {
		return nil, err
	}
	return &Consumer{
		client: client, processor: p, log: log, cfg: cfg, name: name,
		calls: awsclient.Client{Log: log, Tracer: otel.Tracer("github.com/juanMaAV92/go-utils/sqs")},
		slots: make(chan struct{}, cfg.WorkerPoolSize),
		// If the deletions fail it stops, instead of processing the whole queue in vain.
		hand: make(chan struct{}, cfg.WorkerPoolSize+max(cfg.WorkerPoolSize, minDeleting)),
		held: map[*lease]struct{}{},
	}, nil
}

func (c *Consumer) warn(ctx context.Context, step, message string, err error, fields ...any) {
	if c.log != nil {
		c.log.Warning(ctx, step, message, append(fields, "consumer", c.name, "error", err.Error())...)
	}
}

func (c *Consumer) fail(ctx context.Context, step, message string, err error, fields ...any) {
	if c.log != nil {
		c.log.Error(ctx, step, message, append(fields, "consumer", c.name, "error", err.Error())...)
	}
}

// Start receives and processes messages until ctx ends, and then waits for what was
// started, up to ShutdownTimeout and 5 s more. It returns nil if all of it finished, and
// ErrShutdown if not: even if a handler ignores that it was cancelled. It can be called
// only once.
//
// It asks only for the messages it can process right away, and keeps each one reserved
// until it is deleted. While there are more waiting it makes several requests at once, up
// to 10, and one when there are none.
func (c *Consumer) Start(ctx context.Context) error {
	if c.started.Swap(true) {
		return errors.New("sqs: the consumer was already started")
	}
	// What was started goes on when ctx ends.
	work, stop := context.WithCancel(context.WithoutCancel(ctx))
	defer c.wg.Wait()
	defer c.abandon()
	defer stop()
	c.wg.Go(func() { c.keep(work) })

	for ctx.Err() == nil {
		c.receive(ctx, work)
	}
	free := c.drain(0, c.cfg.ShutdownTimeout)
	if free == cap(c.hand) {
		return nil
	}
	c.cancelAll()
	if left := cap(c.hand) - c.drain(free, lastTimeout); left > 0 {
		return fmt.Errorf("%w: %d messages were still in hand", ErrShutdown, left)
	}
	return ErrShutdown
}

// drain waits until nothing is in hand or the time passes. It returns how many places of
// hand it has, and free is how many it had.
func (c *Consumer) drain(free int, limit time.Duration) int {
	timer := time.NewTimer(limit)
	defer timer.Stop()
	for ; free < cap(c.hand); free++ {
		select {
		case c.hand <- struct{}{}:
		case <-timer.C:
			return free
		}
	}
	return free
}

// reserve waits for a free slot and takes up to MaxMessages of them, each with its place
// in hand. It returns 0 if ctx ends.
func (c *Consumer) reserve(ctx context.Context) int {
	select {
	case <-ctx.Done():
		return 0
	case c.hand <- struct{}{}:
	}
	select {
	case <-ctx.Done():
		<-c.hand
		return 0
	case c.slots <- struct{}{}:
	}
	for n := 1; n < c.cfg.MaxMessages; n++ {
		select {
		case c.hand <- struct{}{}:
		default:
			return n
		}
		select {
		case c.slots <- struct{}{}:
		default:
			<-c.hand
			return n
		}
	}
	return c.cfg.MaxMessages
}

// help makes requests besides the first one while there are messages.
func (c *Consumer) help(ctx, work context.Context) {
	c.mu.Lock()
	defer c.mu.Unlock()
	// As many as it takes to fill the slots, and another one for those that are freed
	// meanwhile. With more, each would ask for one message.
	enough := (c.cfg.WorkerPoolSize+c.cfg.MaxMessages-1)/c.cfg.MaxMessages + 1
	if c.receivers == min(enough, maxReceivers)-1 {
		return
	}
	c.receivers++
	c.wg.Go(func() {
		for c.receive(ctx, work) > 0 {
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		c.receivers--
	})
}

// receive makes one request, for as many messages as free slots, and starts to process
// what arrives. It returns how many did.
func (c *Consumer) receive(ctx, work context.Context) int {
	free := c.reserve(ctx)
	if free == 0 {
		return 0
	}
	msgs, err := c.poll(ctx, free)
	for range free - len(msgs) {
		<-c.slots
		<-c.hand
	}
	if ctx.Err() != nil {
		if len(msgs) > 0 {
			c.wg.Go(func() {
				c.giveBack(work, msgs)
				for range msgs {
					<-c.slots
					<-c.hand
				}
			})
		}
		return 0
	}
	if len(msgs) == free { // there may be more
		c.help(ctx, work)
	}
	for _, msg := range msgs {
		l := c.hold(work, msg)
		go c.process(work, l)
	}
	if err != nil {
		c.fail(ctx, "sqs.receive", "failed, trying again later", err, "wait", c.cfg.PollErrorBackoff.String())
		select {
		case <-ctx.Done():
		case <-time.After(c.cfg.PollErrorBackoff):
		}
	}
	return len(msgs)
}

func (c *Consumer) poll(ctx context.Context, n int) ([]types.Message, error) {
	ctx, cancel := context.WithTimeout(ctx, c.cfg.WaitTime+answerTimeout)
	defer cancel()
	out, err := c.client.ReceiveMessage(ctx, &awssqs.ReceiveMessageInput{
		QueueUrl: &c.cfg.QueueURL, MaxNumberOfMessages: int32(n), //nolint:gosec // up to 10
		WaitTimeSeconds:       int32(c.cfg.WaitTime / time.Second),
		VisibilityTimeout:     int32(c.cfg.VisibilityTimeout / time.Second),
		MessageAttributeNames: []string{"All"},
		MessageSystemAttributeNames: []types.MessageSystemAttributeName{
			types.MessageSystemAttributeNameApproximateReceiveCount, types.MessageSystemAttributeNameMessageGroupId,
		},
	})
	if err != nil {
		return nil, awsclient.Error("sqs: receive messages", err)
	}
	return out.Messages, nil
}

var errGoexit = errors.New("sqs: the handler ended its goroutine")

// process runs the handler and then deletes the message, or lets it arrive again.
func (c *Consumer) process(ctx context.Context, l *lease) {
	err := errGoexit
	defer func() {
		if errors.Is(err, errGoexit) {
			c.fail(ctx, "sqs.process", "failed", err, "message_id", aws.ToString(l.msg.MessageId))
		}
		c.finish(ctx, l, err)
	}()
	body, attrs := open(l.msg)
	r := Received{ID: aws.ToString(l.msg.MessageId), GroupID: l.msg.Attributes["MessageGroupId"], Attributes: attrs}
	r.ReceiveCount, _ = strconv.Atoi(l.msg.Attributes["ApproximateReceiveCount"])
	err = c.calls.Do(msgattr.Extract(ctx, attrs), awsclient.Call{
		Step: "sqs.process", Name: "process " + queueName(c.cfg.QueueURL), Kind: trace.SpanKindConsumer,
		Attrs: append(queueAttributes(c.cfg.QueueURL, c.name, semconv.MessagingOperationTypeProcess),
			semconv.MessagingMessageID(r.ID), semconv.MessagingMessageBodySize(len(body)), attribute.Int("messaging.message.receive_count", r.ReceiveCount)),
	}, func(ctx context.Context, call *awsclient.Call) error {
		ctx, cancel := context.WithCancelCause(context.WithValue(ctx, receivedKey{}, r))
		defer cancel(nil)
		c.begin(l, cancel)
		err := c.call(ctx, body, call)
		if lost := c.lostBy(l); lost != nil {
			if err == nil || errors.Is(err, lost) {
				return lost
			}
			return fmt.Errorf("%w: %w", lost, err)
		}
		if err != nil && errors.Is(context.Cause(ctx), ErrShutdown) && !errors.Is(err, ErrShutdown) {
			return fmt.Errorf("%w: %w", ErrShutdown, err)
		}
		return err
	})
}

// call runs the handler. A panic is an error of the message.
func (c *Consumer) call(ctx context.Context, body []byte, call *awsclient.Call) (err error) {
	defer func() {
		if r := recover(); r != nil {
			call.Add(attribute.String("stack", string(debug.Stack())))
			err = fmt.Errorf("sqs: the handler panicked: %v", r)
		}
	}()
	return c.processor.ProcessMessage(ctx, body)
}

// finish is called when the handler returns.
func (c *Consumer) finish(ctx context.Context, l *lease, err error) {
	c.mu.Lock()
	l.running = false
	back := false
	if err != nil && !l.over {
		c.forget(l)
		back = c.stopping
	}
	over := l.over
	c.mu.Unlock()
	<-c.slots
	if back { // it was cancelled, so it did not fail by itself
		c.giveBack(ctx, []types.Message{l.msg})
	}
	if over {
		<-c.hand
		return
	}
	c.remove(ctx, l)
}
