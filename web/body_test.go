package web

import (
	"net/http"
	"strings"
	"testing"

	"github.com/juanMaAV92/go-utils/internal/logtest"
	"github.com/juanMaAV92/go-utils/timeutil"
)

func TestJSON_EncodeFailureIs500(t *testing.T) {
	m := NewMux(&logtest.Recorder{})
	m.Handle("GET /", func(w http.ResponseWriter, _ *http.Request) error { return JSON(w, 200, make(chan int)) })
	wantError(t, serve(m, "GET", "/", ""), 500, "INTERNAL_ERROR")
}

func TestNoContent(t *testing.T) {
	m := NewMux(nil)
	m.Handle("GET /", func(w http.ResponseWriter, _ *http.Request) error { return NoContent(w) })
	if w := serve(m, "GET", "/", ""); w.Code != 204 || w.Body.Len() != 0 {
		t.Errorf("got %d %s", w.Code, w.Body)
	}
}

type newUser struct {
	Name string        `json:"name" validate:"required"`
	Age  int           `json:"age"`
	Born timeutil.Date `json:"born"`
}

func bindMux[T any](mws ...Middleware) *Mux {
	m := NewMux(&logtest.Recorder{})
	m.Handle("POST /", func(w http.ResponseWriter, r *http.Request) error {
		v, err := Bind[T](r)
		if err != nil {
			return err
		}
		return JSON(w, 200, v)
	}, mws...)
	return m
}

func TestBind_Table(t *testing.T) {
	const good = `{"name":"ana","age":3,"born":null}`
	for name, c := range map[string]struct {
		contentType, body string
		status            int
		code, message     string
	}{
		"valid":             {"application/json", good, 200, "", ""},
		"charset":           {"application/json; charset=utf-8", good, 200, "", ""},
		"json suffix":       {"application/merge-patch+json", good, 200, "", ""},
		"no content type":   {"", good, 200, "", ""},
		"trailing newline":  {"", good + "\n", 200, "", ""},
		"missing field":     {"", `{"age":3}`, 400, "VALIDATION_FAILED", "name is required"},
		"broken":            {"", `{"name":`, 400, "INVALID_REQUEST_BODY", "not valid JSON"},
		"two documents":     {"", good + good, 400, "INVALID_REQUEST_BODY", "not valid JSON"},
		"empty":             {"", ``, 400, "INVALID_REQUEST_BODY", "required"},
		"spaces":            {"", " \n", 400, "INVALID_REQUEST_BODY", "required"},
		"null":              {"", ` null `, 400, "INVALID_REQUEST_BODY", "required"},
		"text at the end":   {"", good + " x", 400, "INVALID_REQUEST_BODY", "not valid JSON"},
		"not UTF-8":         {"", "{\"name\":\"a\xff\"}", 400, "INVALID_REQUEST_BODY", "not valid JSON"},
		"wrong type":        {"", `{"name":"ana","age":"abc"}`, 400, "INVALID_REQUEST_BODY", "age has the wrong type"},
		"wrong date":        {"", `{"name":"ana","born":"abc"}`, 400, "INVALID_REQUEST_BODY", ""},
		"text":              {"text/plain", good, 415, "UNSUPPORTED_MEDIA_TYPE", ""},
		"form":              {"application/x-www-form-urlencoded", "name=a", 415, "UNSUPPORTED_MEDIA_TYPE", ""},
		"too large":         {"", `{"name":"` + strings.Repeat("a", DefaultBodyLimit) + `"}`, 413, "REQUEST_ENTITY_TOO_LARGE", ""},
		"too large trailer": {"", good + strings.Repeat(" ", DefaultBodyLimit), 413, "REQUEST_ENTITY_TOO_LARGE", ""},
	} {
		t.Run(name, func(t *testing.T) {
			var headers []string
			if c.contentType != "" {
				headers = []string{"Content-Type", c.contentType}
			}
			w := serve(bindMux[newUser](), "POST", "/", c.body, headers...)
			if c.status == 200 {
				if w.Code != 200 || w.Body.String() != good {
					t.Errorf("got %d %s", w.Code, w.Body)
				}
				return
			}
			body := wantError(t, w, c.status, c.code)
			text := strings.Join(body.Messages, " ")
			if !strings.Contains(text, c.message) || strings.Contains(text, "abc") {
				t.Errorf("got messages %q", text)
			}
		})
	}
}

func TestBind_OtherTypes(t *testing.T) {
	for name, w := range map[string]int{
		"map":             serve(bindMux[map[string]any](), "POST", "/", `{"a":1}`).Code,
		"strings":         serve(bindMux[[]string](), "POST", "/", `["a"]`).Code,
		"structs":         serve(bindMux[[]newUser](), "POST", "/", `[{"name":"a"}]`).Code,
		"pointer":         serve(bindMux[*newUser](), "POST", "/", `{"name":"a"}`).Code,
		"number":          serve(bindMux[int](), "POST", "/", `5`).Code,
		"slice of errors": 600 - serve(bindMux[[]newUser](), "POST", "/", `[{}]`).Code,
		"null pointer":    600 - serve(bindMux[*newUser](), "POST", "/", `null`).Code,
	} {
		if w != 200 {
			t.Errorf("%s: got %d", name, w)
		}
	}
}

func TestBodyLimit_InnerWins(t *testing.T) {
	body := `{"name":"` + strings.Repeat("a", 40) + `"}`
	m := bindMux[newUser](BodyLimit(100))
	m.Use(BodyLimit(10))
	if w := serve(m, "POST", "/", body); w.Code != 200 {
		t.Errorf("a route can raise the limit, got %d", w.Code)
	}
	m = bindMux[newUser](BodyLimit(10))
	m.Use(BodyLimit(100))
	wantError(t, serve(m, "POST", "/", body), 413, "REQUEST_ENTITY_TOO_LARGE")
	if w := serve(bindMux[newUser](BodyLimit(DefaultBodyLimit*3)), "POST", "/", `{"name":"`+strings.Repeat("a", DefaultBodyLimit*2)+`"}`); w.Code != 200 {
		t.Errorf("BodyLimit replaces the default of Bind, got %d", w.Code)
	}
}
