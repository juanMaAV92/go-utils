package postgres

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/juanMaAV92/go-utils/logger"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	semconv "go.opentelemetry.io/otel/semconv/v1.34.0"
	"go.opentelemetry.io/otel/trace"
)

// tracer makes a span for each statement and logs the slow ones. It never looks at the
// arguments.
type tracer struct {
	otel trace.Tracer
	log  logger.Logger
	cfg  Config
}

var (
	_ pgx.QueryTracer    = (*tracer)(nil)
	_ pgx.BatchTracer    = (*tracer)(nil)
	_ pgx.CopyFromTracer = (*tracer)(nil)
)

func newTracer(cfg Config, log logger.Logger) *tracer {
	return &tracer{otel: otel.Tracer("github.com/juanMaAV92/go-utils/postgres"), log: log, cfg: cfg}
}

type statementKey struct{}

type statement struct {
	sql   string
	start time.Time
	span  trace.Span
}

func (t *tracer) begin(ctx context.Context, operation, sql string) context.Context {
	ctx, span := t.otel.Start(ctx, operation, trace.WithSpanKind(trace.SpanKindClient))
	if span.IsRecording() {
		span.SetAttributes(semconv.DBSystemNamePostgreSQL, semconv.DBNamespace(t.cfg.Name), semconv.DBOperationName(operation),
			semconv.DBQueryText(shortSQL(sql)), semconv.ServerAddress(t.cfg.Host), semconv.ServerPort(t.cfg.Port))
	}
	return context.WithValue(ctx, statementKey{}, &statement{sql: sql, start: time.Now(), span: span})
}

func (t *tracer) end(ctx context.Context, err error) {
	s, ok := ctx.Value(statementKey{}).(*statement)
	if !ok {
		return
	}
	defer s.span.End()
	if err = translate(ctx, "", err); err != nil {
		text := err.Error()
		if pgErr, ok := errors.AsType[*Error](err); ok {
			text = pgErr.Code
			s.span.SetAttributes(semconv.DBResponseStatusCode(pgErr.Code))
		}
		s.span.SetStatus(codes.Error, text)
	}
	if took := time.Since(s.start); t.log != nil && t.cfg.SlowQuery > 0 && took >= t.cfg.SlowQuery {
		t.log.Warning(ctx, "postgres.query", "slow query",
			"sql", shortSQL(s.sql), "duration_ms", float64(took.Microseconds())/1000)
	}
}

func (t *tracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	return t.begin(ctx, operation(data.SQL), data.SQL)
}

func (t *tracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	t.end(ctx, data.Err)
}

func (t *tracer) TraceBatchStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceBatchStartData) context.Context {
	return t.begin(ctx, "BATCH", "")
}

func (t *tracer) TraceBatchQuery(context.Context, *pgx.Conn, pgx.TraceBatchQueryData) {}

func (t *tracer) TraceBatchEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceBatchEndData) {
	t.end(ctx, data.Err)
}

func (t *tracer) TraceCopyFromStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceCopyFromStartData) context.Context {
	return t.begin(ctx, "COPY", "COPY "+data.TableName.Sanitize())
}

func (t *tracer) TraceCopyFromEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceCopyFromEndData) {
	t.end(ctx, data.Err)
}

// operation returns the first word of a statement, after its comments.
func operation(sql string) string {
	for {
		sql = strings.TrimLeft(sql, " \t\r\n(")
		end, skip := "", 0
		switch {
		case strings.HasPrefix(sql, "--"):
			end, skip = "\n", 1
		case strings.HasPrefix(sql, "/*"):
			end, skip = "*/", 2
		default:
			n := 0
			for n < len(sql) && (sql[n]|0x20) >= 'a' && (sql[n]|0x20) <= 'z' {
				n++
			}
			if n == 0 {
				return "QUERY"
			}
			return strings.ToUpper(sql[:n])
		}
		i := strings.Index(sql, end)
		if i < 0 {
			return "QUERY"
		}
		sql = sql[i+skip:]
	}
}
