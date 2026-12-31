// Package logtest records log lines so that tests can check them.
package logtest

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/juanMaAV92/go-utils/logger"
)

// Entry is one log line.
type Entry struct {
	Level         logger.Level
	Step, Message string
	Fields        map[string]any
}

// Recorder is a logger.Logger that keeps its lines. Unlike the real one it hides
// nothing, so a test can tell whether the caller did. Fatal does not exit.
type Recorder struct {
	mu      sync.Mutex
	entries []Entry
}

var _ logger.Logger = (*Recorder)(nil)

// Entries returns the lines written so far, only those of the given levels if any.
func (r *Recorder) Entries(levels ...logger.Level) []Entry {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Entry
	for _, e := range r.entries {
		match := len(levels) == 0
		for _, l := range levels {
			match = match || l == e.Level
		}
		if match {
			out = append(out, e)
		}
	}
	return out
}

// Text returns everything that was logged, to look for leaks.
func (r *Recorder) Text() string {
	var b strings.Builder
	for _, e := range r.Entries() {
		fmt.Fprintf(&b, "%d %s %s", e.Level, e.Step, e.Message)
		for k, v := range e.Fields {
			if raw, ok := v.([]byte); ok {
				v = string(raw)
			}
			fmt.Fprintf(&b, " %s=%+v", k, v)
		}
		b.WriteByte('\n')
	}
	return b.String()
}

func (r *Recorder) add(level logger.Level, step, message string, args []any) {
	fields := make(map[string]any, len(args)/2)
	for i := 0; i+1 < len(args); i += 2 {
		fields[fmt.Sprint(args[i])] = args[i+1]
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.entries = append(r.entries, Entry{level, step, message, fields})
}

func (r *Recorder) Fatal(_ context.Context, step, message string, args ...any) {
	r.add(logger.FatalLevel, step, message, args)
}

func (r *Recorder) Error(_ context.Context, step, message string, args ...any) {
	r.add(logger.ErrorLevel, step, message, args)
}

func (r *Recorder) Warning(_ context.Context, step, message string, args ...any) {
	r.add(logger.WarningLevel, step, message, args)
}

func (r *Recorder) Info(_ context.Context, step, message string, args ...any) {
	r.add(logger.InfoLevel, step, message, args)
}

func (r *Recorder) Debug(_ context.Context, step, message string, args ...any) {
	r.add(logger.DebugLevel, step, message, args)
}
