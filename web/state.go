package web

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/netip"
)

type stateKey struct{}

// state is what the parts of a request share. It is a pointer in the context, so
// an outer middleware sees what an inner one wrote, which http.Request does not
// allow: ServeMux writes the pattern in its own copy.
type state struct {
	w         *responseWriter
	route     string // pattern that matched, empty for a 404
	requestID string
	clientIP  netip.Addr
	status    int           // for the access log, when it is not the one sent
	limited   io.ReadCloser // body wrapped by the last BodyLimit
	body      io.ReadCloser // the same body without a limit
}

func stateOf(ctx context.Context) *state {
	s, _ := ctx.Value(stateKey{}).(*state)
	return s
}

// withState prepares w and r once per request.
func withState(w http.ResponseWriter, r *http.Request) (http.ResponseWriter, *http.Request) {
	if stateOf(r.Context()) != nil {
		return w, r
	}
	rw := &responseWriter{ResponseWriter: w}
	return rw, r.WithContext(context.WithValue(r.Context(), stateKey{}, &state{w: rw}))
}

// responseWriter remembers what was sent.
type responseWriter struct {
	http.ResponseWriter
	status int // 0 until the response starts
	bytes  int64
}

func (w *responseWriter) WriteHeader(status int) {
	if w.status == 0 && (status >= 200 || status == http.StatusSwitchingProtocols) {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *responseWriter) Write(b []byte) (int, error) {
	w.start()
	n, err := w.ResponseWriter.Write(b)
	w.bytes += int64(n)
	return n, err
}

// ReadFrom keeps the fast path of net/http for files.
func (w *responseWriter) ReadFrom(r io.Reader) (int64, error) {
	w.start()
	n, err := io.Copy(w.ResponseWriter, r)
	w.bytes += n
	return n, err
}

func (w *responseWriter) Flush() {
	w.start()
	_ = http.NewResponseController(w.ResponseWriter).Flush()
}

// Hijack hands over the connection, as WebSocket libraries need. If the original
// cannot, as in HTTP/2, the error is http.ErrNotSupported and the response can still
// be written.
func (w *responseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	conn, rw, err := http.NewResponseController(w.ResponseWriter).Hijack()
	if err == nil && w.status == 0 {
		w.status = http.StatusSwitchingProtocols // nothing else may be written
	}
	return conn, rw, err
}

// Unwrap lets http.ResponseController reach the original.
func (w *responseWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *responseWriter) start() {
	if w.status == 0 {
		w.status = http.StatusOK
	}
}
