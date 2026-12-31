package web

import (
	"context"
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
func (s *Server) Ready(checks ...Check) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.draining.Load() {
			answerHealth(w, http.StatusServiceUnavailable, health{Status: "unavailable"})
			return
		}
		errs := make([]error, len(checks))
		var wg sync.WaitGroup
		for i, c := range checks {
			wg.Go(func() { errs[i] = runLimited(r.Context(), checkTimeout, c.Fn) })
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

func answerHealth(w http.ResponseWriter, status int, h health) {
	w.Header().Set("Cache-Control", "no-store")
	_ = JSON(w, status, h)
}
