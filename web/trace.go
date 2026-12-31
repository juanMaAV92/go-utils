package web

import (
	"net/http"
	"strings"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	semconv "go.opentelemetry.io/otel/semconv/v1.34.0"
	"go.opentelemetry.io/otel/trace"
)

// Trace opens a server span per request and continues the trace of the caller. The
// span is named after the route, such as "GET /users/{id}". The query is left out.
// The service name comes from the telemetry package.
func Trace() Middleware {
	tracer := otel.Tracer("github.com/juanMaAV92/go-utils/web")
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w, r = withState(w, r)
			ctx := otel.GetTextMapPropagator().Extract(r.Context(), propagation.HeaderCarrier(r.Header))
			ctx, span := tracer.Start(ctx, r.Method, trace.WithSpanKind(trace.SpanKindServer), trace.WithAttributes(
				semconv.HTTPRequestMethodKey.String(r.Method),
				semconv.URLPath(redactor.URL(r.URL.Path)),
				semconv.ServerAddress(r.Host),
				semconv.UserAgentOriginal(r.UserAgent()),
			))
			returned := false
			defer func() {
				s := stateOf(ctx)
				status := s.finalStatus(returned)
				span.SetAttributes(semconv.HTTPResponseStatusCode(status))
				if ip := ClientIP(r); ip.IsValid() {
					span.SetAttributes(semconv.ClientAddress(ip.String()))
				}
				if s.route != "" {
					route := s.route[strings.IndexByte(s.route, '/'):]
					span.SetName(r.Method + " " + route)
					span.SetAttributes(semconv.HTTPRoute(route))
				}
				if status >= 500 {
					span.SetStatus(codes.Error, http.StatusText(status))
				}
				span.End()
			}()
			next.ServeHTTP(w, r.WithContext(ctx))
			returned = true
		})
	}
}
