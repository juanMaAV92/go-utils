package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

type benchUser struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Email string `json:"email"`
}

func BenchmarkMux(b *testing.B) {
	run := func(b *testing.B, h http.Handler) {
		b.ReportAllocs()
		r := httptest.NewRequest("GET", "/svc/users/id500", nil)
		for b.Loop() {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			if w.Code != 200 {
				b.Fatal(w.Code)
			}
		}
	}
	std := http.NewServeMux()
	std.HandleFunc("GET /svc/users", func(http.ResponseWriter, *http.Request) {})
	std.HandleFunc("GET /svc/health", func(http.ResponseWriter, *http.Request) {})
	std.HandleFunc("GET /svc/users/{id}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(200)
		_ = json.NewEncoder(w).Encode(benchUser{r.PathValue("id"), "n", "e"})
	})
	m := NewMux(nil)
	m.Handle("GET /svc/users", ok)
	m.Handle("GET /svc/health", ok)
	m.Handle("GET /svc/users/{id}", func(w http.ResponseWriter, r *http.Request) error {
		return JSON(w, 200, benchUser{r.PathValue("id"), "n", "e"})
	})
	b.Run("servemux", func(b *testing.B) { run(b, std) })
	b.Run("web", func(b *testing.B) { run(b, m) })
}
