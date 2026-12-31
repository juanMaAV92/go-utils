package logger

import (
	"context"
	"io"
	"log/slog"
	"os"

	"github.com/juanMaAV92/go-utils/redact"
	"go.opentelemetry.io/otel/trace"
)

// Level represents the minimum severity to emit.
type Level uint8

const (
	FatalLevel Level = iota
	ErrorLevel
	WarningLevel
	InfoLevel
	DebugLevel
)

// slogLevel maps our Level to slog.Level.
// Fatal uses a custom level above Error so it passes any level filter.
var slogLevel = map[Level]slog.Level{
	FatalLevel:   slog.Level(12),
	ErrorLevel:   slog.LevelError,
	WarningLevel: slog.LevelWarn,
	InfoLevel:    slog.LevelInfo,
	DebugLevel:   slog.LevelDebug,
}

// Logger is the interface all consumers depend on.
// Fatal logs at a critical level and then calls os.Exit(1).
type Logger interface {
	Fatal(ctx context.Context, step, message string, args ...any)
	Error(ctx context.Context, step, message string, args ...any)
	Warning(ctx context.Context, step, message string, args ...any)
	Info(ctx context.Context, step, message string, args ...any)
	Debug(ctx context.Context, step, message string, args ...any)
}

type logger struct {
	sl       *slog.Logger
	redactor *redact.Redactor
	exit     func(code int)
}

// New creates a Logger. serviceName is attached to every log entry.
// environment controls output: "local" → text (human-readable), anything else → JSON.
// Credentials in the message and in the fields are hidden; see the redact package.
func New(serviceName, environment string, opts ...Option) Logger {
	return newLogger(os.Stdout, serviceName, environment, opts...)
}

func newLogger(w io.Writer, serviceName, environment string, opts ...Option) *logger {
	cfg := applyOptions(opts...)
	return &logger{
		sl:       slog.New(buildHandlerTo(w, cfg.level, environment)).With("service", serviceName, "instance", instance()),
		redactor: redact.New(cfg.sensitiveKeys...),
		exit:     os.Exit,
	}
}

// timeFormat is UTC with milliseconds. It, the levels and the names of the fields are
// shared with the services of other languages, so that one search finds all of them.
const timeFormat = "2006-01-02T15:04:05.000Z"

func levelName(l slog.Level) string {
	switch {
	case l > slog.LevelError:
		return "fatal"
	case l >= slog.LevelError:
		return "error"
	case l >= slog.LevelWarn:
		return "warn"
	case l >= slog.LevelInfo:
		return "info"
	}
	return "debug"
}

// instance tells apart the copies of a service. Containers set HOSTNAME.
func instance() string {
	if name := os.Getenv("HOSTNAME"); name != "" {
		return name
	}
	name, err := os.Hostname()
	if err != nil {
		return "unknown"
	}
	return name
}

func buildHandlerTo(w io.Writer, level slog.Level, environment string) slog.Handler {
	hopts := &slog.HandlerOptions{
		Level: level,
		ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			switch a.Key {
			case slog.MessageKey:
				a.Key = "message"
			case slog.LevelKey:
				if l, ok := a.Value.Any().(slog.Level); ok {
					a.Value = slog.StringValue(levelName(l))
				}
			case slog.TimeKey:
				if a.Value.Kind() == slog.KindTime {
					a.Value = slog.StringValue(a.Value.Time().UTC().Format(timeFormat))
				}
			}
			return a
		},
	}

	otelWrap := func(h slog.Handler) slog.Handler {
		return &otelHandler{Handler: h}
	}

	if environment == "local" {
		return otelWrap(slog.NewTextHandler(w, hopts))
	}
	return otelWrap(slog.NewJSONHandler(w, hopts))
}

// newWithWriter creates a Logger that writes to w. Used in tests.
func newWithWriter(w io.Writer, serviceName string, opts ...Option) Logger {
	return newLogger(w, serviceName, "production", opts...)
}

// otelHandler wraps any slog.Handler and injects OTel trace_id/span_id
// from the context into every log record when a valid span is active.
type otelHandler struct {
	slog.Handler
}

func (h *otelHandler) Handle(ctx context.Context, r slog.Record) error {
	span := trace.SpanFromContext(ctx)
	if span.SpanContext().IsValid() {
		r.AddAttrs(
			slog.String("trace_id", span.SpanContext().TraceID().String()),
			slog.String("span_id", span.SpanContext().SpanID().String()),
		)
	}
	return h.Handler.Handle(ctx, r)
}

// WithAttrs and WithGroup re-wrap the derived handler so the OTel injection
// survives slog's builder methods (e.g. the .With("service", ...) in New).
// Without these, method promotion would return the unwrapped inner handler
// and Handle above would never run.
func (h *otelHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &otelHandler{Handler: h.Handler.WithAttrs(attrs)}
}

func (h *otelHandler) WithGroup(name string) slog.Handler {
	return &otelHandler{Handler: h.Handler.WithGroup(name)}
}

func (l *logger) Fatal(ctx context.Context, step, message string, args ...any) {
	l.log(ctx, FatalLevel, step, message, args)
	l.exit(1)
}

func (l *logger) Error(ctx context.Context, step, message string, args ...any) {
	l.log(ctx, ErrorLevel, step, message, args)
}

func (l *logger) Warning(ctx context.Context, step, message string, args ...any) {
	l.log(ctx, WarningLevel, step, message, args)
}

func (l *logger) Info(ctx context.Context, step, message string, args ...any) {
	l.log(ctx, InfoLevel, step, message, args)
}

func (l *logger) Debug(ctx context.Context, step, message string, args ...any) {
	l.log(ctx, DebugLevel, step, message, args)
}

func (l *logger) log(ctx context.Context, level Level, step, message string, args []any) {
	sl := slogLevel[level]
	if !l.sl.Enabled(ctx, sl) {
		return
	}
	l.sl.LogAttrs(ctx, sl, l.redactor.String(message), l.fields(step, args)...)
}
