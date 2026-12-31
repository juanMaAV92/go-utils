package web

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"time"
)

// checkTimeout limits each Check.
const checkTimeout = 2 * time.Second

// Check tells whether something the service needs is working.
type Check struct {
	Name string
	Fn   func(ctx context.Context) error
}

type health struct {
	Status string            `json:"status"`
	Checks map[string]string `json:"checks,omitempty"`
}

// Live answers 200 while the process can answer. Do not add checks here: a restart
// does not fix a database that is down.
func (s *Server) Live() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { answerHealth(w, 200, health{Status: "ok"}) })
}

// Ready answers 200 if every check passes, and 503 if one fails or the server is
// stopping. The error of a check goes to the log, not to the response.
//
// Each check has at most one run at a time, which requests that coincide share. A
// check that ignores its context therefore holds one goroutine, not one per request,
// and fails until that run ends.
func (s *Server) Ready(checks ...Check) http.Handler {
	shared := make([]sharedCheck, len(checks))
	for i, c := range checks {
		shared[i].fn = c.Fn
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.draining.Load() {
			answerHealth(w, http.StatusServiceUnavailable, health{Status: "unavailable"})
			return
		}
		errs := make([]error, len(checks))
		var wg sync.WaitGroup
		for i := range shared {
			wg.Go(func() { errs[i] = shared[i].run(r.Context()) })
		}
		wg.Wait()
		result, failed := map[string]string{}, false
		for i, c := range checks {
			result[c.Name] = "ok"
			if errs[i] != nil {
				result[c.Name], failed = "fail", true
				if s.log != nil {
					s.log.Warning(r.Context(), "web.ready", "a check failed", "check", c.Name, "error", redactor.Error(errs[i]))
				}
			}
		}
		if failed {
			answerHealth(w, http.StatusServiceUnavailable, health{"unavailable", result})
			return
		}
		answerHealth(w, http.StatusOK, health{Status: "ok"})
	})
}

// sharedCheck runs fn at most once at a time.
type sharedCheck struct {
	fn      func(ctx context.Context) error
	mu      sync.Mutex
	current *checkRun // nil when fn is not running
}

type checkRun struct {
	ctx  context.Context // ends at checkTimeout
	done chan struct{}   // closed after err is set
	err  error
}

// run starts fn, or joins the run in progress, and waits for it at most until the
// limit of that run.
func (c *sharedCheck) run(ctx context.Context) error {
	c.mu.Lock()
	run := c.current
	if run == nil {
		// Others may join, so the run must outlive the request that started it.
		runCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), checkTimeout)
		run = &checkRun{ctx: runCtx, done: make(chan struct{})}
		c.current = run
		go func() {
			defer cancel()
			err := call(runCtx, c.fn)
			c.mu.Lock()
			run.err, c.current = err, nil
			c.mu.Unlock()
			close(run.done)
		}()
	}
	c.mu.Unlock()
	select {
	case <-run.done:
		return run.err
	case <-run.ctx.Done():
		return fmt.Errorf("the check has not ended after %s: %w", checkTimeout, run.ctx.Err())
	case <-ctx.Done():
		return ctx.Err()
	}
}

func answerHealth(w http.ResponseWriter, status int, h health) {
	w.Header().Set("Cache-Control", "no-store")
	_ = JSON(w, status, h)
}
