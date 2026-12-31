package web

import (
	"bufio"
	"context"
	stderrors "errors"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/juanMaAV92/go-utils/internal/logtest"
	"github.com/juanMaAV92/go-utils/logger"
)

// running starts s and returns its URL and the result of Run.
func running(t *testing.T, ctx context.Context, s *Server) (string, <-chan error) {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()
	for s.Addr() == nil {
		select {
		case err := <-done:
			t.Fatalf("Run ended: %v", err)
		case <-time.After(time.Millisecond):
		}
	}
	return "http://" + s.Addr().String(), done
}

func get(url string) (int, error) {
	resp, err := http.Get(url)
	if err != nil {
		return 0, err
	}
	defer func() { _ = resp.Body.Close() }()
	_, err = io.ReadAll(resp.Body)
	return resp.StatusCode, err
}

type calls struct {
	mu   sync.Mutex
	list []string
}

func (c *calls) add(name string) { c.mu.Lock(); defer c.mu.Unlock(); c.list = append(c.list, name) }

func TestServer_Shutdown(t *testing.T) {
	var order calls
	entered, release := make(chan struct{}), make(chan struct{})
	m := NewMux(nil)
	s := NewServer("127.0.0.1:0", m, nil, WithDrainDelay(300*time.Millisecond))
	m.Handle("GET /slow", func(w http.ResponseWriter, r *http.Request) error {
		close(entered)
		<-release
		if r.Context().Err() != nil {
			t.Error("the shutdown must not cancel the requests in progress")
		}
		order.add("request")
		return ok(w, r)
	})
	m.HandleHTTP("GET /ready", s.Ready())
	for _, name := range []string{"db", "queue"} {
		s.OnClose(name, func(context.Context) error { order.add(name); return nil })
	}
	ctx, cancel := context.WithCancel(t.Context())
	url, done := running(t, ctx, s)
	if code, err := get(url + "/ready"); code != 200 {
		t.Errorf("got %d, %v", code, err)
	}
	slow := make(chan int, 1)
	go func() { code, _ := get(url + "/slow"); slow <- code }()
	<-entered
	cancel()
	for { // it still accepts connections while it drains
		code, err := get(url + "/ready")
		if err != nil {
			t.Fatalf("the server closed before draining: %v", err)
		}
		if code == 503 {
			break
		}
	}
	close(release)
	if code := <-slow; code != 200 {
		t.Errorf("the request in progress got %d", code)
	}
	if err := <-done; err != nil {
		t.Errorf("Run: %v", err)
	}
	if want := []string{"request", "queue", "db"}; !reflect.DeepEqual(order.list, want) {
		t.Errorf("got %v, want %v", order.list, want)
	}
}

func TestServer_ShutdownTimeout(t *testing.T) {
	entered := make(chan struct{})
	m := NewMux(nil)
	m.Handle("GET /", func(_ http.ResponseWriter, r *http.Request) error {
		close(entered)
		<-r.Context().Done() // only when the connection is cut
		return nil
	})
	s := NewServer("127.0.0.1:0", m, nil, WithShutdownTimeout(20*time.Millisecond))
	closed := false
	s.OnClose("db", func(context.Context) error { closed = true; return nil })
	ctx, cancel := context.WithCancel(t.Context())
	url, done := running(t, ctx, s)
	go func() { _, _ = get(url) }()
	<-entered
	cancel()
	if err := <-done; !stderrors.Is(err, context.DeadlineExceeded) || !closed {
		t.Errorf("got %v, closed %v", err, closed)
	}
}

func TestServer_CloseErrors(t *testing.T) {
	var order calls
	log := &logtest.Recorder{}
	s := NewServer("127.0.0.1:0", NewMux(nil), log, WithCloseTimeout(20*time.Millisecond))
	s.OnClose("db", func(context.Context) error { order.add("db"); return nil })
	s.OnClose("cache", func(context.Context) error { order.add("cache"); return stderrors.New("boom") })
	s.OnClose("queue", func(context.Context) error { order.add("queue"); panic("oops") })
	hang := make(chan struct{})
	defer close(hang)
	s.OnClose("stuck", func(context.Context) error { order.add("stuck"); <-hang; return nil })
	ctx, cancel := context.WithCancel(t.Context())
	_, done := running(t, ctx, s)
	cancel()
	err := <-done
	if err == nil {
		t.Fatal("expected an error")
	}
	for _, want := range []string{"cache: boom", "queue: panic: oops", "stuck: "} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%q is missing in %v", want, err)
		}
	}
	if want := []string{"stuck", "queue", "cache", "db"}; !reflect.DeepEqual(order.list, want) {
		t.Errorf("got %v", order.list)
	}
}

func TestServer_PortInUse(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ln.Close() }()
	s := NewServer(ln.Addr().String(), NewMux(nil), nil)
	closed := false
	s.OnClose("db", func(context.Context) error { closed = true; return nil })
	if err := s.Run(t.Context()); !stderrors.Is(err, syscall.EADDRINUSE) || !closed {
		t.Errorf("got %v, closed %v", err, closed)
	}
}

// The child process of this test has a request that never ends.
func TestServer_SecondSignal(t *testing.T) {
	if mode := os.Getenv("WEB_TEST_SERVER"); mode != "" {
		m := NewMux(nil)
		m.Handle("GET /", func(http.ResponseWriter, *http.Request) error { _, _ = os.Stdout.WriteString("entered\n"); select {} })
		s := NewServer("127.0.0.1:0", m, nil, WithShutdownTimeout(time.Hour))
		go func() {
			for s.Addr() == nil {
				time.Sleep(time.Millisecond)
			}
			_, _ = os.Stdout.WriteString(s.Addr().String() + "\n")
			for !s.draining.Load() {
				time.Sleep(time.Millisecond)
			}
			_, _ = os.Stdout.WriteString("draining\n")
		}()
		ctx := context.Background()
		if mode == "own handler" { // as many programs do in main
			ctx, _ = signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
		}
		_ = s.Run(ctx)
		os.Exit(0)
	}
	for _, mode := range []string{"plain", "own handler"} {
		t.Run(mode, func(t *testing.T) { secondSignal(t, mode) })
	}
}

func secondSignal(t *testing.T, mode string) {
	cmd := exec.Command(os.Args[0], "-test.run=^TestServer_SecondSignal$")
	cmd.Env = append(os.Environ(), "WEB_TEST_SERVER="+mode)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	guard := time.AfterFunc(20*time.Second, func() { _ = cmd.Process.Kill() })
	defer guard.Stop()
	lines := bufio.NewScanner(out)
	lines.Scan()
	addr := lines.Text()
	go func() { _, _ = get("http://" + addr) }()
	lines.Scan() // entered
	_ = cmd.Process.Signal(syscall.SIGTERM)
	for lines.Scan() && lines.Text() != "draining" {
		continue
	}
	_ = cmd.Process.Signal(syscall.SIGTERM)
	var exit *exec.ExitError
	if err := cmd.Wait(); !stderrors.As(err, &exit) || exit.Sys().(syscall.WaitStatus).Signal() != syscall.SIGTERM {
		t.Errorf("the second signal must end the process at once, got %v", err)
	}
}

func TestReady(t *testing.T) {
	good := Check{"queue", func(context.Context) error { return nil }}
	log := &logtest.Recorder{}
	s := NewServer("", NewMux(nil), log)
	if w := serve(s.Ready(good), "GET", "/", ""); w.Code != 200 || w.Body.String() != `{"status":"ok"}` {
		t.Errorf("got %d %s", w.Code, w.Body)
	}
	w := serve(s.Ready(good,
		Check{"db", func(context.Context) error { return stderrors.New("dial: password=abc refused") }},
		Check{"cache", func(context.Context) error { panic("oops") }},
	), "GET", "/", "")
	if want := `{"status":"unavailable","checks":{"cache":"fail","db":"fail","queue":"ok"}}`; w.Code != 503 || w.Body.String() != want {
		t.Errorf("got %d %s", w.Code, w.Body)
	}
	if text := log.Text(); len(log.Entries(logger.WarningLevel)) != 2 || !strings.Contains(text, "refused") || strings.Contains(text, "abc") {
		t.Errorf("got %s", text)
	}
	if w := serve(s.Live(), "GET", "/", ""); w.Code != 200 || w.Body.String() != `{"status":"ok"}` {
		t.Errorf("got %d %s", w.Code, w.Body)
	}
}
