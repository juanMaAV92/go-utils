// Package awsclient is what the packages of AWS have in common: how to connect, and
// errors, logs and spans that do not show what was sent.
package awsclient

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/smithy-go"
	"github.com/juanMaAV92/go-utils/logger"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

const (
	dialTimeout = 5 * time.Second
	// headerTimeout is longer than a long poll of SQS, which takes up to 20 s to answer.
	headerTimeout = 30 * time.Second
)

// Load returns the configuration for a region, with the credentials of the environment.
// Unlike the default one, it does not wait forever for a server that stops answering.
func Load(ctx context.Context, region string) (aws.Config, error) {
	if region == "" {
		return aws.Config{}, errors.New("aws: Region is required")
	}
	client := awshttp.NewBuildableClient().
		WithDialerOptions(func(d *net.Dialer) { d.Timeout = dialTimeout }).
		WithTransportOptions(func(t *http.Transport) { t.ResponseHeaderTimeout = headerTimeout })
	cfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(region), awsconfig.WithHTTPClient(client))
	if err != nil {
		return aws.Config{}, fmt.Errorf("aws: load the configuration: %w", err)
	}
	return cfg, nil
}

// failure has a cause whose text is long or may quote what was sent.
type failure struct {
	text  string
	cause error
}

func (e *failure) Error() string { return e.text }
func (e *failure) Unwrap() error { return e.cause }

// Error adds operation to err. Of an answer of AWS it shows the code and the message,
// but not the message of a rejected value, because it may quote it.
func Error(operation string, err error) error {
	if err == nil {
		return nil
	}
	answer, ok := errors.AsType[smithy.APIError](err)
	if !ok {
		return fmt.Errorf("%s: %w", operation, err)
	}
	text := operation + ": " + answer.ErrorCode()
	quotes := func(s string) bool { return strings.Contains(answer.ErrorCode(), s) }
	if message := answer.ErrorMessage(); message != "" && !slices.ContainsFunc([]string{"Invalid", "Validation", "Malformed"}, quotes) {
		text += ": " + message
	}
	return &failure{text, err}
}

// Code returns the code of the answer of AWS, or "" if err is not one.
func Code(err error) string {
	if answer, ok := errors.AsType[smithy.APIError](err); ok {
		return answer.ErrorCode()
	}
	return ""
}

// Client makes the span and the log line of each call.
type Client struct {
	Log      logger.Logger // optional
	Tracer   trace.Tracer
	Expected []error // those that are not a failure, and are not logged
}

// Call is one call to AWS.
type Call struct {
	Step  string // of the log, such as "s3.put_object"
	Name  string // of the span; empty is Step
	Kind  trace.SpanKind
	Attrs []attribute.KeyValue // for the span and the log
}

// Add adds what is only known afterwards.
func (c *Call) Add(attrs ...attribute.KeyValue) { c.Attrs = append(c.Attrs, attrs...) }

// Do runs fn in a span and logs how it ended: as a warning if the caller gave up.
func (c Client) Do(ctx context.Context, call Call, fn func(ctx context.Context, call *Call) error) error {
	name := call.Name
	if name == "" {
		name = call.Step
	}
	call.Attrs = slices.Clone(call.Attrs)
	ctx, span := c.Tracer.Start(ctx, name, trace.WithSpanKind(call.Kind))
	defer span.End()
	err := fn(ctx, &call)
	span.SetAttributes(call.Attrs...)
	if err != nil {
		span.SetStatus(codes.Error, err.Error())
	}
	if c.Log == nil || slices.ContainsFunc(c.Expected, func(e error) bool { return errors.Is(err, e) }) {
		return err
	}
	fields := make([]any, 0, 2*len(call.Attrs)+2)
	for _, a := range call.Attrs {
		fields = append(fields, string(a.Key), a.Value.AsInterface())
	}
	switch {
	case err == nil:
		c.Log.Info(ctx, call.Step, "done", fields...)
	case ctx.Err() != nil:
		c.Log.Warning(ctx, call.Step, "failed", append(fields, "error", err.Error())...)
	default:
		c.Log.Error(ctx, call.Step, "failed", append(fields, "error", err.Error())...)
	}
	return err
}
