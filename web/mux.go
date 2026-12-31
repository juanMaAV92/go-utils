// Package web builds HTTP services on net/http: handlers that return an error,
// one place that turns errors into responses, middlewares and an orderly shutdown.
package web

import (
	"net/http"
	"slices"

	"github.com/juanMaAV92/go-utils/errors"
	"github.com/juanMaAV92/go-utils/logger"
)

// Handler answers a request. If it returns an error, Mux writes the response.
type Handler func(w http.ResponseWriter, r *http.Request) error

// Middleware wraps a handler. Any func(http.Handler) http.Handler works.
type Middleware = func(http.Handler) http.Handler

// Mux is http.ServeMux with handlers that return errors, middlewares, and JSON
// for 404 and 405. Register everything before serving.
type Mux struct {
	log         logger.Logger
	mux         *http.ServeMux
	middlewares []Middleware
	handler     http.Handler
}

// NewMux returns an empty Mux. log receives the cause of every 5xx; without it
// they go to slog.Default.
func NewMux(log logger.Logger) *Mux {
	m := &Mux{log: log, mux: http.NewServeMux()}
	m.Use()
	return m
}

// Use adds middlewares for every request, also those without a route. The first
// one is the outermost.
func (m *Mux) Use(mws ...Middleware) {
	m.middlewares = append(m.middlewares, mws...)
	m.handler = wrap(http.HandlerFunc(m.route), m.middlewares)
}

// Handle registers h for a http.ServeMux pattern, such as "GET /users/{id}".
// The middlewares apply only to this route.
func (m *Mux) Handle(pattern string, h Handler, mws ...Middleware) {
	m.HandleHTTP(pattern, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		WriteError(w, r, m.log, h(w, r))
	}), mws...)
}

// HandleHTTP registers a standard handler.
func (m *Mux) HandleHTTP(pattern string, h http.Handler, mws ...Middleware) {
	m.mux.Handle(pattern, wrap(h, mws))
}

func (m *Mux) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w, r = withState(w, r)
	m.handler.ServeHTTP(w, r)
}

func (m *Mux) route(w http.ResponseWriter, r *http.Request) {
	h, pattern := m.mux.Handler(r)
	if s := stateOf(r.Context()); s != nil {
		s.route = pattern
	}
	if pattern != "" {
		m.mux.ServeHTTP(w, r)
		return
	}
	// ServeMux answers 404 and 405 with plain text: find out which one it is.
	answer := discard{header: http.Header{}}
	h.ServeHTTP(&answer, r)
	if answer.status == http.StatusMethodNotAllowed {
		w.Header()["Allow"] = answer.header["Allow"]
		WriteError(w, r, m.log, errors.ErrMethodNotAllowed())
		return
	}
	WriteError(w, r, m.log, errors.ErrNotFound())
}

func wrap(h http.Handler, mws []Middleware) http.Handler {
	for _, mw := range slices.Backward(mws) {
		h = mw(h)
	}
	return h
}

// discard keeps the status and headers of a response and drops its body.
type discard struct {
	header http.Header
	status int
}

func (d *discard) Header() http.Header         { return d.header }
func (d *discard) Write(b []byte) (int, error) { return len(b), nil }
func (d *discard) WriteHeader(status int)      { d.status = status }
