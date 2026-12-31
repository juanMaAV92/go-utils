package redact

import (
	"fmt"
	"strings"
	"testing"
)

func benchJSON(size int) string {
	var b strings.Builder
	b.WriteString(`{"items":[`)
	for i := 0; b.Len() < size; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"id":%d,"name":"user %d","email":"u%d@example.com","active":true}`, i, i, i)
	}
	b.WriteString(`],"access_token":"abcdefghijklmnop"}`)
	return b.String()
}

func BenchmarkString(b *testing.B) {
	r := New()
	for name, in := range map[string]string{
		"clean":   "user created id=42 status=active in 12ms",
		"pair":    "login failed user=ana password=abcdef attempts=3",
		"json_1k": benchJSON(1 << 10),
	} {
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				r.String(in)
			}
		})
	}
}

func BenchmarkValue(b *testing.B) {
	r := New()
	in := account{Name: "ana", Password: "abc"}
	b.Run("struct", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			r.Value(in)
		}
	})
}

func BenchmarkBody(b *testing.B) {
	r := New()
	in := []byte(benchJSON(4 << 10))
	b.Run("json_4k", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			r.Body(in)
		}
	})
}
