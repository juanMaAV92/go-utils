package echoadapter

import (
	stderrors "errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"

	"github.com/juanMaAV92/go-utils/errors"
	"github.com/juanMaAV92/go-utils/identity"
	"github.com/juanMaAV92/go-utils/internal/logtest"
	"github.com/juanMaAV92/go-utils/logger"
	"github.com/juanMaAV92/go-utils/testutil"
	"github.com/juanMaAV92/go-utils/web"
	"github.com/labstack/echo/v4"
)

// serve runs handler in Echo with the error handler of this package.
func serve(handler echo.HandlerFunc) (*httptest.ResponseRecorder, *logtest.Recorder) {
	log := &logtest.Recorder{}
	e := echo.New()
	e.HTTPErrorHandler = HTTPErrorHandler(log)
	e.GET("/x", handler)
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/x", nil))
	return rec, log
}

func TestHTTPErrorHandler(t *testing.T) {
	type want struct {
		status        int
		code, message string
	}
	cases := map[string]struct {
		err  error
		want want
	}{
		"wrapped":        {fmt.Errorf("pay: %w", errors.New(409, "PAID", []string{"ya se pagó"})), want{409, "PAID", "ya se pagó"}},
		"inside of echo": {echo.NewHTTPError(400).SetInternal(errors.ErrConflict()), want{409, "CONFLICT", "conflict"}},
		"other status":   {echo.NewHTTPError(418, "short and stout"), want{418, "418", "short and stout"}},
		"not an error":   {echo.NewHTTPError(200), want{500, "INTERNAL_ERROR", "internal server error"}},
		"any":            {stderrors.New("boom"), want{500, "INTERNAL_ERROR", "internal server error"}},
	}
	for _, status := range []int{400, 401, 403, 404, 405, 408, 409, 413, 415, 422, 429, 500, 502, 503} {
		std := errors.FromStatus(status)
		cases[fmt.Sprint(status)] = struct {
			err  error
			want want
		}{echo.NewHTTPError(status, "private"), want{status, std.Code, std.Messages[0]}}
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			rec, log := serve(func(echo.Context) error { return tc.err })
			testutil.AssertStatus(t, rec, tc.want.status)
			var got errors.ErrorResponse
			testutil.DecodeJSON(t, rec, &got)
			if got.Code != tc.want.code || len(got.Messages) != 1 || got.Messages[0] != tc.want.message {
				t.Errorf("got %+v", got)
			}
			if lines := len(log.Entries()); (lines == 1) != (tc.want.status >= 500) {
				t.Errorf("got %d lines", lines)
			}
		})
	}
}

func TestHTTPErrorHandler_LogsCause(t *testing.T) {
	for _, err := range []error{
		stderrors.New("the disk is full"),
		errors.ErrInternalServer().WithCause(stderrors.New("the disk is full")),
		echo.NewHTTPError(500, "x").SetInternal(stderrors.New("the disk is full")),
	} {
		rec, log := serve(func(echo.Context) error { return err })
		if len(log.Entries(logger.ErrorLevel)) != 1 || !strings.Contains(log.Text(), "the disk is full") {
			t.Errorf("got %s", log.Text())
		}
		if strings.Contains(rec.Body.String(), "disk") {
			t.Errorf("the client saw the cause: %s", rec.Body)
		}
	}
}

func TestHTTPErrorHandler_Committed(t *testing.T) {
	for _, err := range []error{stderrors.New("the disk is full"), errors.ErrConflict("taken"), echo.NewHTTPError(404)} {
		rec, log := serve(func(c echo.Context) error {
			_ = c.String(200, "half")
			return err
		})
		if rec.Code != 200 || rec.Body.String() != "half" {
			t.Errorf("got %d %s", rec.Code, rec.Body)
		}
		if len(log.Entries(logger.ErrorLevel)) != 1 {
			t.Errorf("%v is lost: %s", err, log.Text())
		}
	}
}

func TestWebAroundEcho(t *testing.T) {
	log := &logtest.Recorder{}
	e := echo.New()
	e.HTTPErrorHandler = HTTPErrorHandler(log)
	e.GET("/missing", func(echo.Context) error { return errors.ErrNotFound() })
	e.GET("/panic", func(echo.Context) error { panic("boom") })
	h := web.Trace()(web.AccessLog(log)(web.Recover(log)(e)))
	for path, status := range map[string]int{"/missing": 404, "/panic": 500} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		lines := log.Entries()
		if rec.Code != status || lines[len(lines)-1].Fields["status"] != status {
			t.Errorf("%s: got %d, %v", path, rec.Code, lines[len(lines)-1])
		}
	}
}

func TestIdentityWithEcho(t *testing.T) {
	e := echo.New()
	e.Use(echo.WrapMiddleware(identity.Middleware(identity.HeaderConfig{})))
	e.GET("/x", func(c echo.Context) error { return c.String(200, identity.GetUserCode(c.Request().Context())) })
	for user, status := range map[string]int{"u1": 200, "": 401} {
		r := httptest.NewRequest(http.MethodGet, "/x", nil)
		r.Header.Set("X-User-Code", user)
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, r)
		if rec.Code != status || status == 200 && rec.Body.String() != user {
			t.Errorf("%q: got %d %s", user, rec.Code, rec.Body)
		}
	}
}

func TestOnlyAdapterImportsEcho(t *testing.T) {
	const module = "github.com/juanMaAV92/go-utils/"
	out, err := exec.Command("go", "list", "-f", "{{.ImportPath}} {{join .Deps \" \"}}", module+"...").Output()
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) < 10 {
		t.Fatalf("only %d packages were listed", len(lines))
	}
	for _, line := range lines {
		pkg, deps, _ := strings.Cut(line, " ")
		if !strings.HasPrefix(pkg, module+"web/echoadapter") && strings.Contains(deps, "labstack/echo") {
			t.Errorf("%s depends on Echo", pkg)
		}
	}
}
