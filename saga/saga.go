// Package saga undoes changes made in other services when a later step fails.
//
// It lives in memory: if the process dies halfway, nothing is undone. For changes
// that fit in one database, use a transaction instead.
package saga

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/juanMaAV92/go-utils/logger"
	"github.com/juanMaAV92/go-utils/redact"
)

const (
	tracerName         = "github.com/juanMaAV92/go-utils/saga"
	defaultUndoTimeout = 10 * time.Second
)

var redactor = redact.New()

// Saga records the steps to undo. Run creates it.
type Saga struct {
	ctx         context.Context
	name        string
	log         logger.Logger // may be nil
	undoTimeout time.Duration

	mu    sync.Mutex
	steps []step
}

type step struct {
	name string
	undo func(ctx context.Context) error
}

// Option configures Run.
type Option func(*Saga)

// WithUndoTimeout sets the time limit of each undo. The default is 10 seconds,
// also for zero or less: an undo without time could not undo anything.
func WithUndoTimeout(d time.Duration) Option {
	return func(s *Saga) {
		if d > 0 {
			s.undoTimeout = d
		}
	}
}

// Run executes fn. If it returns an error or panics, the steps made with Do are
// undone in reverse order, even if ctx is already cancelled. A failed undo does
// not stop the others; its error is joined to the one from fn. A panic continues
// after the undos.
//
// If fn returns nil nothing is undone, even if it ignored the error of a step.
// log may be nil.
func Run(ctx context.Context, name string, log logger.Logger, fn func(s *Saga) error, opts ...Option) error {
	ctx, span := otel.Tracer(tracerName).Start(ctx, "saga "+name)
	defer span.End()
	s := &Saga{ctx: ctx, name: name, log: log, undoTimeout: defaultUndoTimeout}
	for _, opt := range opts {
		opt(s)
	}

	returned := false
	defer func() {
		if !returned { // panic or runtime.Goexit: undo and let it continue
			span.SetStatus(codes.Error, "panic")
			_ = s.undoAll()
		}
	}()
	err := fn(s)
	returned = true
	if err == nil {
		return nil
	}
	fail(span, err)
	if undoErr := s.undoAll(); undoErr != nil {
		return errors.Join(err, undoErr)
	}
	return err
}

// Context returns the context of the saga, for work that needs no undo.
func (s *Saga) Context() context.Context { return s.ctx }

// Do runs a step and registers how to undo it. undo also runs when the step
// itself fails, with stepErr set, because a call that timed out may have been
// applied: it must accept that there is nothing to undo. To skip it, return
// NotApplied from do.
//
// undo may be nil. Do is safe for concurrent use, but fn must wait for its
// goroutines before it returns.
func Do[T any](
	s *Saga, name string,
	do func(ctx context.Context) (T, error),
	undo func(ctx context.Context, result T, stepErr error) error,
) (T, error) {
	var result T
	if err := s.ctx.Err(); err != nil {
		return result, err
	}
	register := func(stepErr error) {
		if undo == nil {
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		s.steps = append(s.steps, step{name, func(ctx context.Context) error { return undo(ctx, result, stepErr) }})
	}

	ctx, span := otel.Tracer(tracerName).Start(s.ctx, name)
	defer span.End()
	returned := false
	defer func() {
		if !returned {
			span.SetStatus(codes.Error, "panic")
			register(fmt.Errorf("saga: step %s panicked", name))
		}
	}()
	result, err := do(ctx)
	returned = true
	if err == nil {
		register(nil)
		return result, nil
	}
	fail(span, err)
	if _, ok := errors.AsType[*notApplied](err); !ok {
		register(err)
	}
	if marked, ok := err.(*notApplied); ok { // only the outer mark is removed
		err = marked.err
	}
	return result, err
}

type notApplied struct{ err error }

func (e *notApplied) Error() string { return e.err.Error() }
func (e *notApplied) Unwrap() error { return e.err }

// NotApplied marks the error of a step that certainly changed nothing, such as a
// 409, so it is not undone. Otherwise the undo could delete what was there before.
func NotApplied(err error) error {
	if err == nil {
		return nil
	}
	return &notApplied{err}
}

func (s *Saga) undoAll() error {
	s.mu.Lock()
	steps := s.steps
	s.steps = nil
	s.mu.Unlock()

	var errs []error
	for _, st := range slices.Backward(steps) {
		if err := s.undo(st); err != nil {
			errs = append(errs, fmt.Errorf("undo %s: %w", st.name, err))
		}
	}
	return errors.Join(errs...)
}

func (s *Saga) undo(st step) (err error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(s.ctx), s.undoTimeout)
	defer cancel()
	ctx, span := otel.Tracer(tracerName).Start(ctx, "undo "+st.name)
	defer span.End()
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("panic: %v", v)
		}
		if err != nil {
			fail(span, err)
		}
		s.logUndo(ctx, st.name, err)
	}()
	return st.undo(ctx)
}

func (s *Saga) logUndo(ctx context.Context, name string, err error) {
	switch {
	case s.log == nil:
	case err != nil:
		s.log.Error(ctx, "saga."+s.name, "undo failed", "undo", name, "error", err)
	default:
		s.log.Warning(ctx, "saga."+s.name, "step undone", "undo", name)
	}
}

func fail(span trace.Span, err error) {
	span.SetStatus(codes.Error, redactor.Error(err))
}
