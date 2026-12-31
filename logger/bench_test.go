package logger

import (
	"io"
	"testing"
	"time"
)

type benchUser struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Email     string    `json:"email"`
	CreatedAt time.Time `json:"created_at"`
}

func BenchmarkInfo(b *testing.B) {
	l := newWithWriter(io.Discard, "bench")
	user := benchUser{ID: "id1", Name: "ana", Email: "a@x.com"}
	b.Run("4_fields", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			l.Info(ctx, "create-user", "user created", "user_id", "id1", "attempt", 1, "elapsed", time.Second, "ok", true)
		}
	})
	b.Run("with_struct", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			l.Info(ctx, "create-user", "user created", "user", user)
		}
	})
}

func BenchmarkDebugDisabled(b *testing.B) {
	l := newWithWriter(io.Discard, "bench")
	b.ReportAllocs()
	for b.Loop() {
		l.Debug(ctx, "create-user", "user created", "user_id", "id1")
	}
}
