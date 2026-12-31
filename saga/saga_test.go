package saga

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

var errBoom = errors.New("boom")

// recorder keeps what each undo received, in order.
type recorder struct {
	mu    sync.Mutex
	calls []string
}

func (r *recorder) add(s string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, s)
}

func (r *recorder) want(t *testing.T, calls ...string) {
	t.Helper()
	if !reflect.DeepEqual(r.calls, calls) {
		t.Errorf("undo calls = %q, want %q", r.calls, calls)
	}
}

// step runs a step that returns "<name>-id" and stepErr; its undo is recorded.
func (r *recorder) step(s *Saga, name string, stepErr, undoErr error) error {
	_, err := Do(s, name,
		func(context.Context) (string, error) { return name + "-id", stepErr },
		func(_ context.Context, id string, err error) error {
			r.add(fmt.Sprintf("%s %v", id, err))
			return undoErr
		})
	return err
}

func TestRun_SuccessUndoesNothing(t *testing.T) {
	var r recorder
	var got string
	err := Run(t.Context(), "x", nil, func(s *Saga) (err error) {
		got, err = Do(s, "a", func(context.Context) (string, error) { return "id", nil },
			func(context.Context, string, error) error { r.add("undone"); return nil })
		return err
	})
	if err != nil || got != "id" {
		t.Errorf("got %q, %v", got, err)
	}
	r.want(t)
}

func TestRun_UndoesInReverseOrder(t *testing.T) {
	var r recorder
	err := Run(t.Context(), "x", nil, func(s *Saga) error {
		for _, name := range []string{"a", "b", "c"} {
			if err := r.step(s, name, nil, nil); err != nil {
				return err
			}
		}
		return errBoom
	})
	if err != errBoom {
		t.Errorf("got %v, want the same error", err)
	}
	r.want(t, "c-id <nil>", "b-id <nil>", "a-id <nil>")
}

func TestRun_UndoesFailedStep(t *testing.T) {
	var r recorder
	err := Run(t.Context(), "x", nil, func(s *Saga) error {
		return errors.Join(r.step(s, "a", nil, nil), r.step(s, "b", errBoom, nil))
	})
	if !errors.Is(err, errBoom) {
		t.Errorf("got %v", err)
	}
	r.want(t, "b-id boom", "a-id <nil>")
}

func TestRun_NotAppliedSkipsUndo(t *testing.T) {
	var r recorder
	err := Run(t.Context(), "x", nil, func(s *Saga) error {
		if err := r.step(s, "a", nil, nil); err != nil {
			return err
		}
		return r.step(s, "b", NotApplied(errBoom), nil)
	})
	if !errors.Is(err, errBoom) || err.Error() != "boom" {
		t.Errorf("got %v", err)
	}
	r.want(t, "a-id <nil>")
	if NotApplied(nil) != nil {
		t.Error("NotApplied(nil) should be nil")
	}
}

func TestRun_UndoFailureDoesNotStopOthers(t *testing.T) {
	var r recorder
	undoErr := errors.New("undo failed")
	err := Run(t.Context(), "x", nil, func(s *Saga) error {
		_ = r.step(s, "a", nil, nil)
		_ = r.step(s, "b", nil, undoErr)
		return errBoom
	})
	if !errors.Is(err, errBoom) || !errors.Is(err, undoErr) {
		t.Errorf("want both errors, got %v", err)
	}
	r.want(t, "b-id <nil>", "a-id <nil>")
}

func TestRun_PanicUndoesAndRepanics(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	var r recorder
	undo := func(name string) func(context.Context, string, error) error {
		return func(ctx context.Context, _ string, stepErr error) error {
			if ctx.Err() != nil {
				t.Errorf("the undo of %s got a cancelled context", name)
			}
			r.add(fmt.Sprintf("%s failed=%v", name, stepErr != nil))
			return nil
		}
	}
	defer func() {
		if v := recover(); v != any("kaboom") {
			t.Errorf("recovered %v, want the original value", v)
		}
		r.want(t, "b failed=true", "a failed=false")
	}()
	_ = Run(ctx, "x", nil, func(s *Saga) error {
		_, _ = Do(s, "a", func(context.Context) (string, error) { return "", nil }, undo("a"))
		_, err := Do(s, "b", func(context.Context) (string, error) { cancel(); panic("kaboom") }, undo("b"))
		return err
	})
	t.Error("Run should panic")
}

func TestRun_UndoPanicIsContained(t *testing.T) {
	var r recorder
	err := Run(t.Context(), "x", nil, func(s *Saga) error {
		_ = r.step(s, "a", nil, nil)
		_, _ = Do(s, "b", func(context.Context) (int, error) { return 0, nil },
			func(context.Context, int, error) error { panic("in undo") })
		return errBoom
	})
	if !errors.Is(err, errBoom) || !strings.Contains(err.Error(), "in undo") {
		t.Errorf("got %v", err)
	}
	r.want(t, "a-id <nil>")
}

func TestRun_UndoTimeout(t *testing.T) {
	for name, c := range map[string]struct {
		opts []Option
		each time.Duration
	}{"default": {nil, 10 * time.Second}, "custom": {[]Option{WithUndoTimeout(time.Second)}, time.Second}, "zero": {[]Option{WithUndoTimeout(0)}, 10 * time.Second}} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				block := func(ctx context.Context, _ int, _ error) error {
					start := time.Now()
					<-ctx.Done()
					if d := time.Since(start); d != c.each {
						t.Errorf("the undo had %s, want %s", d, c.each)
					}
					return ctx.Err()
				}
				ok := func(context.Context) (int, error) { return 0, nil }
				start := time.Now()
				err := Run(t.Context(), "x", nil, func(s *Saga) error {
					_, _ = Do(s, "a", ok, block)
					_, _ = Do(s, "b", ok, block)
					return errBoom
				}, c.opts...)
				if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != 2*c.each {
					t.Errorf("got %v after %s", err, time.Since(start))
				}
			})
		})
	}
}

func TestDo_CancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	err := Run(ctx, "x", nil, func(s *Saga) error {
		_, err := Do(s, "a",
			func(context.Context) (int, error) { t.Error("the step ran"); return 0, nil },
			func(context.Context, int, error) error { t.Error("the undo ran"); return nil })
		return err
	})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("got %v", err)
	}
}

func TestDo_NilUndo(t *testing.T) {
	err := Run(t.Context(), "x", nil, func(s *Saga) error {
		_, err := Do(s, "a", func(context.Context) (int, error) { return 0, errBoom }, nil)
		return err
	})
	if err != errBoom {
		t.Errorf("got %v", err)
	}
}

func TestDo_Concurrent(t *testing.T) {
	var r recorder
	err := Run(t.Context(), "x", nil, func(s *Saga) error {
		var wg sync.WaitGroup
		for i := range 20 {
			wg.Go(func() { _ = r.step(s, fmt.Sprint(i), nil, nil) })
		}
		wg.Wait()
		return errBoom
	})
	if err != errBoom || len(r.calls) != 20 {
		t.Errorf("got %v and %d undos", err, len(r.calls))
	}
}

func TestRun_IgnoredStepErrorIsNotUndone(t *testing.T) {
	var r recorder
	if err := Run(t.Context(), "x", nil, func(s *Saga) error {
		_ = r.step(s, "a", errBoom, nil)
		return nil
	}); err != nil {
		t.Error(err)
	}
	r.want(t)
}

func TestRun_GoexitUndoes(t *testing.T) {
	var r recorder
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = Run(context.Background(), "x", nil, func(s *Saga) error {
			_ = r.step(s, "a", nil, nil)
			runtime.Goexit()
			return nil
		})
	}()
	<-done
	r.want(t, "a-id <nil>")
}

func TestRun_Spans(t *testing.T) {
	rec := tracetest.NewSpanRecorder()
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(rec)))
	t.Cleanup(func() { otel.SetTracerProvider(previous) })

	var r recorder
	_ = Run(t.Context(), "link-account", nil, func(s *Saga) error {
		return r.step(s, "create-account", errors.New(`Post "https://h/a?token=abc": EOF`), nil)
	})
	names := map[string]sdktrace.ReadOnlySpan{}
	for _, s := range rec.Ended() {
		names[s.Name()] = s
		text := s.Status().Description
		for _, e := range s.Events() {
			text += fmt.Sprint(e.Attributes)
		}
		if strings.Contains(text, "abc") {
			t.Errorf("span %q leaks a credential: %s", s.Name(), text)
		}
	}
	root, step, undo := names["saga link-account"], names["create-account"], names["undo create-account"]
	if root == nil || step == nil || undo == nil || len(names) != 3 {
		t.Fatalf("got spans %v", names)
	}
	if root.Status().Code != codes.Error || step.Status().Code != codes.Error || undo.Status().Code == codes.Error {
		t.Errorf("unexpected statuses: %v %v %v", root.Status(), step.Status(), undo.Status())
	}
	for _, child := range []sdktrace.ReadOnlySpan{step, undo} {
		if child.Parent().SpanID() != root.SpanContext().SpanID() {
			t.Errorf("%q is not a child of the saga", child.Name())
		}
	}
}

type logSpy struct {
	mu    sync.Mutex
	lines []string
}

func (l *logSpy) record(level string, step, message string, args []any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprint(level, " ", step, " ", message, " ", args))
}
func (l *logSpy) Fatal(_ context.Context, s, m string, a ...any)   { l.record("fatal", s, m, a) }
func (l *logSpy) Error(_ context.Context, s, m string, a ...any)   { l.record("error", s, m, a) }
func (l *logSpy) Warning(_ context.Context, s, m string, a ...any) { l.record("warning", s, m, a) }
func (l *logSpy) Info(_ context.Context, s, m string, a ...any)    { l.record("info", s, m, a) }
func (l *logSpy) Debug(_ context.Context, s, m string, a ...any)   { l.record("debug", s, m, a) }

// When the saga panics nobody receives its error, so a failed undo must be logged.
func TestRun_LogsFailedUndo(t *testing.T) {
	var r recorder
	spy := &logSpy{}
	func() {
		defer func() { _ = recover() }()
		_ = Run(t.Context(), "link", spy, func(s *Saga) error {
			_ = r.step(s, "create", nil, errBoom)
			panic("kaboom")
		})
	}()
	all := strings.Join(spy.lines, "\n")
	if !strings.Contains(all, "error saga.link") || !strings.Contains(all, "create") || !strings.Contains(all, "boom") {
		t.Errorf("got %q", spy.lines)
	}
}
