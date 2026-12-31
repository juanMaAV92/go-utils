package awsclient

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	awshttp "github.com/aws/aws-sdk-go-v2/aws/transport/http"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/smithy-go"
	"github.com/juanMaAV92/go-utils/internal/awstest"
	"github.com/juanMaAV92/go-utils/internal/logtest"
	"github.com/juanMaAV92/go-utils/logger"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

func TestMain(m *testing.M) { awstest.Main(m) }

func TestLoad_Region(t *testing.T) {
	if _, err := Load(t.Context(), ""); err == nil {
		t.Error("without a region it should fail")
	}
	cfg, err := Load(t.Context(), "sa-east-1")
	if err != nil || cfg.Region != "sa-east-1" {
		t.Errorf("got %q, %v", cfg.Region, err)
	}
}

func TestLoad_Timeouts(t *testing.T) {
	cfg, err := Load(t.Context(), "us-east-1")
	if err != nil {
		t.Fatal(err)
	}
	client, ok := cfg.HTTPClient.(*awshttp.BuildableClient)
	if !ok {
		t.Fatalf("got %T", cfg.HTTPClient)
	}
	if got := client.GetDialer().Timeout; got != 5*time.Second {
		t.Errorf("dial: %s", got)
	}
	// Longer than a long poll of SQS, which takes up to 20 s to answer.
	if got := client.GetTransport().ResponseHeaderTimeout; got != 30*time.Second {
		t.Errorf("headers: %s", got)
	}
	if client.GetTimeout() != 0 {
		t.Error("a limit for the whole request would cut big downloads")
	}
}

func TestLoad_ReachesTheServer(t *testing.T) {
	cfg, err := Load(t.Context(), "us-east-1")
	if err != nil {
		t.Fatal(err)
	}
	endpoint := awstest.Endpoint(t)
	client := sqs.NewFromConfig(cfg, func(o *sqs.Options) { o.BaseEndpoint = &endpoint })
	if _, err := client.ListQueues(t.Context(), nil); err != nil {
		t.Error(err)
	}
}

func apiError(code, message string) error {
	return &smithy.OperationError{ServiceID: "SQS", OperationName: "SendMessage",
		Err: &smithy.GenericAPIError{Code: code, Message: message}}
}

func TestError_Text(t *testing.T) {
	denied := apiError("AccessDenied", "User x is not authorized to perform sqs:SendMessage")
	if got := Error("sqs: send", denied).Error(); got != "sqs: send: AccessDenied: User x is not authorized to perform sqs:SendMessage" {
		t.Errorf("got %q", got)
	}
	for _, code := range []string{"ValidationException", "InvalidParameterValue", "InvalidMessageContents", "MalformedQueryString"} {
		err := Error("sqs: send", apiError(code, "Value 'hunter2' is not valid"))
		if text := err.Error(); strings.Contains(text, "hunter2") || !strings.Contains(text, code) {
			t.Errorf("got %q", text)
		}
		if e, ok := errors.AsType[smithy.APIError](err); !ok || e.ErrorCode() != code {
			t.Errorf("%s: the cause is lost", code)
		}
	}
	if err := Error("x", context.Canceled); !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
	if Error("x", nil) != nil {
		t.Error("nil is not an error")
	}
}

func TestCode(t *testing.T) {
	if got := Code(Error("x", apiError("ConflictException", ""))); got != "ConflictException" {
		t.Errorf("got %q", got)
	}
	if got := Code(http.ErrServerClosed); got != "" {
		t.Errorf("got %q", got)
	}
}

func TestDo(t *testing.T) {
	spans := tracetest.NewInMemoryExporter()
	tracer := sdktrace.NewTracerProvider(sdktrace.WithSyncer(spans)).Tracer("test")
	expected, boom := errors.New("expected"), errors.New("boom")
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	for name, tc := range map[string]struct {
		ctx    context.Context
		err    error
		status codes.Code
		levels []logger.Level
	}{
		"ok":        {t.Context(), nil, codes.Unset, []logger.Level{logger.InfoLevel}},
		"error":     {t.Context(), boom, codes.Error, []logger.Level{logger.ErrorLevel}},
		"expected":  {t.Context(), expected, codes.Error, nil},
		"cancelled": {cancelled, context.Canceled, codes.Error, []logger.Level{logger.WarningLevel}},
	} {
		spans.Reset()
		log := &logtest.Recorder{}
		c := Client{Log: log, Tracer: tracer, Expected: []error{expected}}
		err := c.Do(tc.ctx, Call{Step: "s3.put", Kind: trace.SpanKindClient, Attrs: []attribute.KeyValue{attribute.String("bucket", "b")}},
			func(_ context.Context, call *Call) error {
				call.Add(attribute.Int("size", 3))
				return tc.err
			})
		if !errors.Is(err, tc.err) {
			t.Errorf("%s: got %v", name, err)
		}
		got := spans.GetSpans()
		if len(got) != 1 || got[0].Name != "s3.put" || got[0].Status.Code != tc.status || len(got[0].Attributes) != 2 {
			t.Errorf("%s: got %+v", name, got)
		}
		entries := log.Entries()
		if len(entries) != len(tc.levels) || len(log.Entries(tc.levels...)) != len(entries) {
			t.Errorf("%s: got %s", name, log.Text())
		}
		if len(entries) == 1 && (entries[0].Fields["bucket"] != "b" || entries[0].Fields["size"] != int64(3)) {
			t.Errorf("%s: got %v", name, entries[0].Fields)
		}
	}
	if err := (Client{Tracer: tracer}).Do(t.Context(), Call{Step: "x"}, func(context.Context, *Call) error { return boom }); !errors.Is(err, boom) {
		t.Errorf("without a logger: %v", err)
	}
}
