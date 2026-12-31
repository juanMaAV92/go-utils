package logger

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	apperrors "github.com/juanMaAV92/go-utils/errors"
)

var ctx = context.Background()

func assertHidden(t *testing.T, line string, secrets ...string) {
	t.Helper()
	for _, s := range secrets {
		if strings.Contains(line, s) {
			t.Errorf("%q leaked: %s", s, line)
		}
	}
}

func TestRedactsMessageAndFields(t *testing.T) {
	var buf bytes.Buffer
	newTestLogger(&buf).Info(ctx, "s", "url ?token=abc", "password", "x1", "body", map[string]any{"secret": "x2", "id": 1}, "note", "pwd=x3")
	line := buf.String()
	assertHidden(t, line, "abc", "x1", "x2", "x3")
	body, ok := parseLog(t, &buf)["body"].(map[string]any)
	if !ok || body["id"] != float64(1) {
		t.Errorf("body should stay a JSON object: %s", line)
	}
}

func TestWithSensitiveKeys(t *testing.T) {
	var buf bytes.Buffer
	newTestLogger(&buf, WithSensitiveKeys("email"), WithSensitiveKeys("phone")).
		Info(ctx, "s", "m", "email", "x1", "phone", "x2", "password", "x3", "name", "ana")
	assertHidden(t, buf.String(), "x1", "x2", "x3")
	if parseLog(t, &buf)["name"] != "ana" {
		t.Error("other fields must stay the same")
	}
}

func TestRedactsSlogAttrsAndGroups(t *testing.T) {
	var buf bytes.Buffer
	newTestLogger(&buf).Info(ctx, "s", "m",
		slog.Group("user", slog.String("password", "x1"), slog.String("name", "ana")),
		slog.String("token", "x2"),
		slog.Group("secret", slog.String("value", "x3")))
	assertHidden(t, buf.String(), "x1", "x2", "x3")
	user, _ := parseLog(t, &buf)["user"].(map[string]any)
	if user["name"] != "ana" {
		t.Errorf("got %v", user)
	}
}

type valuer struct{}

func (valuer) LogValue() slog.Value {
	return slog.GroupValue(slog.String("token", "x1"), slog.Int("id", 7))
}

func TestRedactsLogValuer(t *testing.T) {
	var buf bytes.Buffer
	newTestLogger(&buf).Info(ctx, "s", "m", "user", valuer{})
	assertHidden(t, buf.String(), "x1")
	user, _ := parseLog(t, &buf)["user"].(map[string]any)
	if user["id"] != float64(7) {
		t.Errorf("got %v", user)
	}
}

func TestUnpairedArgumentIsRedacted(t *testing.T) {
	var buf bytes.Buffer
	l := newTestLogger(&buf)
	l.Info(ctx, "s", "m", "token=x1")
	l.Info(ctx, "s", "m", map[string]string{"token": "x2"}, "k", "v")
	assertHidden(t, buf.String(), "x1", "x2")
	if !strings.Contains(buf.String(), `"k":"v"`) {
		t.Errorf("the pair after a bad key was lost: %s", buf.String())
	}
}

type badError struct{}

func (*badError) Error() string { panic("boom") }

func TestErrorField(t *testing.T) {
	var typedNil *badError
	cases := []struct {
		name string
		err  error
		want any
	}{
		{"plain", errors.New("boom"), "boom"},
		{"nil", nil, nil},
		{"typed nil", typedNil, nil},
		{"panics", &badError{}, "[FILTERED]"},
		{"with cause", apperrors.ErrInternalServer().WithCause(io.EOF), "HTTP_STATUS=500 CODE=INTERNAL_ERROR MESSAGES=[internal server error] CAUSE=EOF"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var buf bytes.Buffer
			newTestLogger(&buf).Error(ctx, "s", "m", "error", c.err)
			entry := parseLog(t, &buf)
			if got, ok := entry["error"]; !ok || got != c.want {
				t.Errorf("got %v, want %v", got, c.want)
			}
		})
	}
}

func TestUnserializableValueStillLogs(t *testing.T) {
	type node struct{ Next *node }
	loop := &node{}
	loop.Next = loop
	var buf bytes.Buffer
	newTestLogger(&buf).Info(ctx, "s", "hello", "value", loop, "id", 1)
	if n := strings.Count(buf.String(), "\n"); n != 1 {
		t.Fatalf("want one line, got %d", n)
	}
	entry := parseLog(t, &buf)
	if entry["message"] != "hello" || entry["value"] != "[FILTERED]" || entry["id"] != float64(1) {
		t.Errorf("got %v", entry)
	}
}

type forbidden struct{ t *testing.T }

func (f forbidden) MarshalJSON() ([]byte, error) {
	f.t.Error("a disabled level must not serialize its arguments")
	return []byte(`1`), nil
}

func TestDisabledLevelDoesNoWork(t *testing.T) {
	var buf bytes.Buffer
	l := newTestLogger(&buf)
	args := []any{"value", forbidden{t}, "password", "x"}
	if n := testing.AllocsPerRun(100, func() { l.Debug(ctx, "s", "m", args...) }); n != 0 {
		t.Errorf("got %v allocations, want 0", n)
	}
	if buf.Len() != 0 {
		t.Errorf("unexpected output: %s", buf.String())
	}
}

func TestLocalTextFormatRedacts(t *testing.T) {
	type user struct {
		Name string `json:"name"`
		Hash string `json:"-"`
	}
	var buf bytes.Buffer
	l := newLogger(&buf, "svc", "local")
	l.Info(ctx, "s", "url ?token=x1", "password", "x2", "user", user{Name: "ana", Hash: "x3"})
	assertHidden(t, buf.String(), "x1", "x2", "x3")
	if json.Valid(buf.Bytes()) || !strings.Contains(buf.String(), "ana") {
		t.Errorf("want readable text, got %s", buf.String())
	}
}

func TestFatal_LogsAndExits(t *testing.T) {
	var buf bytes.Buffer
	l := newLogger(&buf, "svc", "production", WithLevel(FatalLevel))
	code := -1
	l.exit = func(c int) { code = c }
	l.Fatal(ctx, "boot", "no database", "dsn", "postgres://u:x1@h/db")
	assertHidden(t, buf.String(), "x1")
	if entry := parseLog(t, &buf); entry["message"] != "no database" || entry["step"] != "boot" {
		t.Errorf("got %v", entry)
	}
	if code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}
}

func TestLevels(t *testing.T) {
	for i, level := range []Level{ErrorLevel, WarningLevel, InfoLevel, DebugLevel} {
		var buf bytes.Buffer
		l := newTestLogger(&buf, WithLevel(level))
		l.Error(ctx, "s", "m")
		l.Warning(ctx, "s", "m")
		l.Info(ctx, "s", "m")
		l.Debug(ctx, "s", "m")
		if n := strings.Count(buf.String(), "\n"); n != i+1 {
			t.Errorf("level %d wrote %d lines, want %d", level, n, i+1)
		}
	}
}

func TestNew(t *testing.T) {
	if New("svc", "production") == nil {
		t.Error("New returned nil")
	}
}

type id [2]byte

func (i id) MarshalText() ([]byte, error) { return []byte("id-" + string(i[:])), nil }

func TestValueWithText(t *testing.T) {
	var buf bytes.Buffer
	newTestLogger(&buf).Info(ctx, "s", "m", "user_id", id{'4', '2'}, "none", (*id)(nil))
	if line := parseLog(t, &buf); line["user_id"] != "id-42" || line["none"] != nil {
		t.Errorf("got %v", line)
	}
	buf.Reset()
	newLogger(&buf, "svc", "local").Info(ctx, "s", "m", "user_id", id{'4', '2'})
	if !strings.Contains(buf.String(), " user_id=id-42") {
		t.Errorf("got %s", buf.String())
	}
}
