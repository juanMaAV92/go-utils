package web

import (
	"context"
	stderrors "errors"
	"fmt"
	stdlog "log"
	"net"
	"net/http"
	"os/signal"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/juanMaAV92/go-utils/logger"
)

// Server runs an http.Handler and stops in order: it reports that it is not ready,
// finishes the requests in progress and closes the resources.
type Server struct {
	log             logger.Logger
	http            *http.Server
	drainDelay      time.Duration
	shutdownTimeout time.Duration
	closeTimeout    time.Duration
	draining        atomic.Bool

	mu      sync.Mutex
	addr    net.Addr
	closers []closer
}

type closer struct {
	name string
	fn   func(ctx context.Context) error
}

// ServerOption configures NewServer.
type ServerOption func(*Server)

// WithReadHeaderTimeout limits the time to receive the headers. Default 5s.
func WithReadHeaderTimeout(d time.Duration) ServerOption {
	return func(s *Server) { s.http.ReadHeaderTimeout = d }
}

// WithReadTimeout limits the time to receive the whole request. Default 30s.
func WithReadTimeout(d time.Duration) ServerOption {
	return func(s *Server) { s.http.ReadTimeout = d }
}

// WithWriteTimeout limits the time to handle a request and send its response.
// Default 60s. It also cuts long downloads.
func WithWriteTimeout(d time.Duration) ServerOption {
	return func(s *Server) { s.http.WriteTimeout = d }
}

// WithIdleTimeout says how long to keep an unused connection. Default 120s.
func WithIdleTimeout(d time.Duration) ServerOption {
	return func(s *Server) { s.http.IdleTimeout = d }
}

// WithDrainDelay waits before closing, already reporting not ready, so the load
// balancer has time to stop sending requests. Default 0.
func WithDrainDelay(d time.Duration) ServerOption { return func(s *Server) { s.drainDelay = d } }

// WithShutdownTimeout limits the wait for the requests in progress. Default 20s.
func WithShutdownTimeout(d time.Duration) ServerOption {
	return func(s *Server) { s.shutdownTimeout = d }
}

// WithCloseTimeout limits the time for all the OnClose functions. Default 10s.
func WithCloseTimeout(d time.Duration) ServerOption { return func(s *Server) { s.closeTimeout = d } }

// NewServer returns a Server for addr, such as ":8080". log may be nil.
func NewServer(addr string, h http.Handler, log logger.Logger, opts ...ServerOption) *Server {
	s := &Server{
		log: log,
		http: &http.Server{
			Addr: addr, Handler: h,
			ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second,
			WriteTimeout: 60 * time.Second, IdleTimeout: 120 * time.Second,
		},
		shutdownTimeout: 20 * time.Second,
		closeTimeout:    10 * time.Second,
	}
	if log != nil {
		s.http.ErrorLog = stdlog.New(warnings{log}, "", 0)
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// OnClose registers how to close a resource. Run calls them in reverse order once
// no request is left.
func (s *Server) OnClose(name string, fn func(ctx context.Context) error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closers = append(s.closers, closer{name, fn})
}

// Addr returns the address in use, or nil before Run listens. It is useful with
// port 0.
func (s *Server) Addr() net.Addr {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addr
}

// Run serves until ctx ends or the process receives SIGINT or SIGTERM, and then
// stops in order. It returns nil after a clean stop. A second signal ends the
// process at once: when the stop begins, no handler of the program receives these
// signals any more. The resources are closed in every case, even if Run cannot
// listen.
func (s *Server) Run(ctx context.Context) error {
	ctx, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	err := s.serve(ctx, stop)
	return stderrors.Join(err, s.close())
}

func (s *Server) serve(ctx context.Context, stop func()) error {
	ln, err := new(net.ListenConfig).Listen(ctx, "tcp", s.http.Addr)
	if err != nil {
		return fmt.Errorf("web: listen: %w", err)
	}
	s.mu.Lock()
	s.addr = ln.Addr()
	s.mu.Unlock()
	s.info("listening", "addr", ln.Addr().String())

	failed := make(chan error, 1)
	go func() { failed <- s.http.Serve(ln) }()
	select {
	case err := <-failed:
		return fmt.Errorf("web: serve: %w", err)
	case <-ctx.Done():
	}
	stop()
	// From here on a signal ends the process, even if the program also handles them,
	// as with a ctx from signal.NotifyContext.
	signal.Reset(syscall.SIGINT, syscall.SIGTERM)
	s.draining.Store(true)
	s.info("stopping")
	time.Sleep(s.drainDelay)

	limit, cancel := context.WithTimeout(context.Background(), s.shutdownTimeout)
	defer cancel()
	if err := s.http.Shutdown(limit); err != nil {
		_ = s.http.Close()
		return fmt.Errorf("web: some requests did not finish in %s: %w", s.shutdownTimeout, err)
	}
	return nil
}

func (s *Server) close() error {
	s.mu.Lock()
	closers := slices.Clone(s.closers)
	s.mu.Unlock()
	var errs []error
	deadline := time.Now().Add(s.closeTimeout)
	for _, c := range slices.Backward(closers) {
		// A resource that takes all the time must not leave the others without any.
		left := max(time.Until(deadline), min(time.Second, s.closeTimeout))
		if err := runLimited(context.Background(), left, c.fn); err != nil {
			errs = append(errs, fmt.Errorf("web: close %s: %w", c.name, err))
		}
	}
	return stderrors.Join(errs...)
}

// runLimited runs fn and stops waiting for it after limit, even if fn ignores its
// context. A panic becomes an error.
func runLimited(ctx context.Context, limit time.Duration, fn func(ctx context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- call(ctx, fn) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// call runs fn. A panic becomes an error.
func call(ctx context.Context, fn func(ctx context.Context) error) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("panic: %v", v)
		}
	}()
	return fn(ctx)
}

func (s *Server) info(message string, args ...any) {
	if s.log != nil {
		s.log.Info(context.Background(), "web.server", message, args...)
	}
}

// warnings sends what net/http reports to the logger.
type warnings struct{ log logger.Logger }

func (w warnings) Write(b []byte) (int, error) {
	w.log.Warning(context.Background(), "web.server", redactor.String(strings.TrimSpace(string(b))))
	return len(b), nil
}
