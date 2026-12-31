package redact

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestString(t *testing.T) {
	r := New()
	cases := []struct{ name, in, want string }{
		{"clean", `user logged in`, `user logged in`},
		{"pair", `login password=abc user=ana`, `login password=[FILTERED] user=ana`},
		{"quoted pair", `password="a b" x=1`, `password=[FILTERED] x=1`},
		{"single quoted pair", `password='a b' x=1`, `password=[FILTERED] x=1`},
		{"spaces around equals", `password = abc x=1`, `password = [FILTERED] x=1`},
		{"empty value", `password= user=ana`, `password=[FILTERED] user=ana`},
		{"bearer", `authorization=Bearer abc.def next`, `authorization=[FILTERED] next`},
		{"camel case json", `body: {"accessToken":"abc","id":7}`, `body: {"accessToken":"[FILTERED]","id":7}`},
		{"escaped quote", `{"password":"a\"b","ok":true}`, `{"password":"[FILTERED]","ok":true}`},
		{"trailing backslash", `{"password":"a\\","ok":true}`, `{"password":"[FILTERED]","ok":true}`},
		{"bare json value", `{"token":12345,"ok":true}`, `{"token":"[FILTERED]","ok":true}`},
		{"json with spaces", `{"token" : "abc" , "ok":true}`, `{"token" : "[FILTERED]" , "ok":true}`},
		{"truncated string", `{"id":1,"token":"abcde`, `{"id":1,"token":"[FILTERED]"`},
		{"truncated before value", `{"id":1,"token":`, `{"id":1,"token":`},
		{"object", `x {"token":{"value":"abc"},"id":1} y`, `x {"token":"[FILTERED]","id":1} y`},
		{"object with braces in strings", `{"token":{"v":"}abc"},"id":1}`, `{"token":"[FILTERED]","id":1}`},
		{"array", `{"token":["a","b"],"id":1}`, `{"token":"[FILTERED]","id":1}`},
		{"truncated object", `{"token":{"value":"ab`, `{"token":"[FILTERED]"`},
		{"escaped json", `{\"password\":\"abc\"}`, `{\"password\":\"[FILTERED]\"}`},
		{"escaped json with inner quote", `{\"password\":\"a\\\"b\",\"ok\":1}`, `{\"password\":\"[FILTERED]\",\"ok\":1}`},
		{"json inside a json string", `{"msg":"{\"password\":\"abc\"}"}`, `{"msg":"{\"password\":\"[FILTERED]\"}"}`},
		{"python dict", `{'password': 'abc', 'id': 1}`, `{'password': '[FILTERED]', 'id': 1}`},
		{"json escaped ampersand", `{"url":"/p?a=1\u0026token=abc\u0026b=2"}`, `{"url":"/p?a=1&token=[FILTERED]&b=2"}`},
		{"truncated escaped ampersand", `{"url":"/p?a=1\u0026token=abc\u0026b=2","x":"`, `{"url":"/p?a=1\u0026token=[FILTERED]\u0026b=2","x":"`},
		{"truncated escaped newline", `{"msg":"x\ntoken=abc y`, `{"msg":"x\ntoken=[FILTERED] y`},
		{"empty value at the end of a json string", `{"url":"/p?token=","id":1}`, `{"url":"/p?token=[FILTERED]","id":1}`},
		{"empty value at the end of a quoted url", `Get "/p?token=": EOF`, `Get "/p?token=[FILTERED]": EOF`},
		{"json escaped newline", `{"msg":"x\ntoken=abc y"}`, `{"msg":"x\ntoken=[FILTERED] y"}`},
		{"unicode escaped key", `{"pass\u0077ord":"abc"}`, `{"pass\u0077ord":"[FILTERED]"}`},
		{"quoted url", `Get "https://h/p?token=abc": EOF`, `Get "https://h/p?token=[FILTERED]": EOF`},
		{"percent encoded key", `/p?access%5Ftoken=abc&q=1`, `/p?access%5Ftoken=[FILTERED]&q=1`},
		{"dotted key", `db.password=abc db.host=h`, `db.password=[FILTERED] db.host=h`},
		{"bracket key", `user[password]=abc&password[0]=def&u=1`, `user[password]=[FILTERED]&password[0]=[FILTERED]&u=1`},
		{"flag", `run --password=abc --v`, `run --password=[FILTERED] --v`},
		{"comma in value", `password=a,b c`, `password=[FILTERED] c`},
		{"comma before next pair", `password=abc,user=ana`, `password=[FILTERED],user=ana`},
		{"cookies", `a=b; token=abc; c=d`, `a=b; token=[FILTERED]; c=d`},
		{"closing parenthesis", `failed (token=abc) again`, `failed (token=[FILTERED]) again`},
		{"dsn", `dial postgres://u:cl@ve@h:5432/db failed`, `dial postgres://u:[FILTERED]@h:5432/db failed`},
		{"url without password", `GET https://h:8080/@ana ok`, `GET https://h:8080/@ana ok`},
		{"quote inside a value", `password=ab"c d" x=1`, `password=[FILTERED] x=1`},
		{"quoted url with text after", `GET "/p?token=abc" failed`, `GET "/p?token=[FILTERED]" failed`},
		{"escaped quoted url", `{\"url\":\"/p?token=abc\",\"id\":1}`, `{\"url\":\"/p?token=[FILTERED]\",\"id\":1}`},
		{"already redacted", `password=[FILTERED] {"token":"[FILTERED]"}`, `password=[FILTERED] {"token":"[FILTERED]"}`},
		{"credential in a json key", `{"/p?token=abc":3,"a:1":2}`, `{"/p?token=[FILTERED]":"[FILTERED]","a:1":2}`},
		{"token_count", `token_count=5`, `token_count=5`},
		{"comparison", `token!=5`, `token!=5`},
		{"mention only", `invalid token: expired`, `invalid token: expired`},
		{"empty", ``, ``},
		{"only separators", `=:="":`, `=:="":`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := r.String(c.in)
			if got != c.want {
				t.Errorf("\n in   %s\n got  %s\n want %s", c.in, got, c.want)
			}
			if again := r.String(got); again != got {
				t.Errorf("not idempotent: %s -> %s", got, again)
			}
		})
	}
}

func TestString_CleanTextDoesNotAllocate(t *testing.T) {
	r := New()
	in := `GET https://h/users?page=1&limit=20 {"id":1,"name":"ana"} status=200`
	if n := testing.AllocsPerRun(100, func() { _ = r.String(in) }); n != 0 {
		t.Errorf("got %v allocations, want 0", n)
	}
}

func TestIsSensitive(t *testing.T) {
	r := New("Correo-Año")
	for _, k := range []string{"password", "PASSWORD", "accessToken", "Access-Token", "access_token", "X-Api-Key", "Set-Cookie", "X-Amz-Signature", "db.password", "correo_año", "CORREO_AÑO"} {
		if !r.IsSensitive(k) {
			t.Errorf("%q should be sensitive", k)
		}
	}
	for _, k := range []string{"", "token_count", "user", "passwords_policy", "_", strings.Repeat("password", 50) + "x"} {
		if r.IsSensitive(k) {
			t.Errorf("%q should not be sensitive", k)
		}
	}
}

func TestNew_ExtraKeys(t *testing.T) {
	const in = `email=a@x.com password=abc`
	if got := New("email").String(in); got != `email=[FILTERED] password=[FILTERED]` {
		t.Errorf("got %s", got)
	}
	if got := New().String(in); got != `email=a@x.com password=[FILTERED]` {
		t.Errorf("got %s", got)
	}
}

func TestDefaultKeys_ReturnsCopy(t *testing.T) {
	DefaultKeys()[0] = "changed"
	if DefaultKeys()[0] == "changed" {
		t.Error("the caller must not be able to change the defaults")
	}
}

func TestBody(t *testing.T) {
	r := New()
	cases := []struct{ name, in, want string }{
		{"json keeps numbers and order", `{"z":1,"password":"x","id":12345678901234567890}`, `{"z":1,"password":"[FILTERED]","id":12345678901234567890}`},
		{"duplicate keys", `{"x":{"password":"a"},"x":1}`, `{"x":{"password":"[FILTERED]"},"x":1}`},
		{"unicode escaped key", `{"pass\u0077ord":"abc"}`, `{"pass\u0077ord":"[FILTERED]"}`},
		{"truncated json", `{"id":1,"token":"ab`, `[FILTERED]`},
		{"truncated escaped key", `{"pass\u0077ord":"ab`, `[FILTERED]`},
		{"truncated clean json", `{"id":1,"name":"an`, `{"id":1,"name":"an`},
		{"form", `password=abc&u=1`, `password=[FILTERED]&u=1`},
		{"form with nested url", `next=https%3A%2F%2Fh%3Ftoken%3Dabc&u=1`, `next=[FILTERED]&u=1`},
		{"xml", `<token>abc</token>`, `[FILTERED]`},
		{"xml with attribute", `<a id="1"><token>abc</token></a>`, `[FILTERED]`},
		{"clean xml", `<name>ana</name>`, `<name>ana</name>`},
		{"multipart", "--x\r\nContent-Disposition: form-data; name=\"password\"\r\n\r\nabc", `[FILTERED]`},
		{"clean text", `ok`, `ok`},
		{"empty", ``, ``},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := r.Body([]byte(c.in)); got != c.want {
				t.Errorf("\n got  %s\n want %s", got, c.want)
			}
		})
	}
}

func TestURL(t *testing.T) {
	r := New()
	cases := []struct{ name, in, want string }{
		{"all parts", `https://u:clave@h/p?access%5Ftoken=abc&q=1#f`, `https://u:[FILTERED]@h/p?access%5Ftoken=[FILTERED]&q=1#f`},
		{"password with reserved characters", `postgres://u:a/b?c#d@h/db`, `postgres://u:[FILTERED]@h/db`},
		{"fragment", `https://h/cb#access_token=abc&state=1`, `https://h/cb#access_token=[FILTERED]&state=1`},
		{"nested url", `/login?next=https%3A%2F%2Fh%3Ftoken%3Dabc&q=1`, `/login?next=[FILTERED]&q=1`},
		{"value with equals", `/p?token=abc==&q=1`, `/p?token=[FILTERED]&q=1`},
		{"names of a url", `/cb?code=abc&Sig=x&key=k&signature=s&state=1`, `/cb?code=[FILTERED]&Sig=[FILTERED]&key=[FILTERED]&signature=[FILTERED]&state=1`},
		{"part of another name", `/p?country_code=CO&sort_key=name&zipcode=1`, `/p?country_code=CO&sort_key=name&zipcode=1`},
		{"nested url with a code", `/login?next=%2Fcb%3Fcode%3Dabc`, `/login?next=[FILTERED]`},
		{"url in a url in a url", `/a?n=/b?n=/c?q=1`, `/a?n=[FILTERED]`},
		{"clean nested url", `/a?n=/b?q=1&p=2`, `/a?n=/b?q=1&p=2`},
		{"code in a fragment", `https://h/cb#code=abc`, `https://h/cb#code=[FILTERED]`},
		{"clean", `https://h:8080/a@b?q=1&x#f`, `https://h:8080/a@b?q=1&x#f`},
		{"not a url", `%zz password=abc x`, `%zz password=[FILTERED] x`},
		{"empty", ``, ``},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := r.URL(c.in); got != c.want {
				t.Errorf("\n got  %s\n want %s", got, c.want)
			}
		})
	}
}

func TestQuery(t *testing.T) {
	in := url.Values{"token": {"a", "b"}, "q": {"1", "2"}, "next": {"/p?token=abc"}}
	before := url.Values{"token": {"a", "b"}, "q": {"1", "2"}, "next": {"/p?token=abc"}}
	want := url.Values{"token": {Placeholder, Placeholder}, "q": {"1", "2"}, "next": {"/p?token=" + Placeholder}}
	if got := New().Query(in); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v", got)
	}
	if !reflect.DeepEqual(in, before) {
		t.Errorf("the input changed: %v", in)
	}
	if New().Query(nil) != nil {
		t.Error("nil should stay nil")
	}
}

func TestHeader(t *testing.T) {
	in := http.Header{"Authorization": {"Bearer abc"}, "Set-Cookie": {"a", "b"}, "Location": {"/p?token=abc"}, "Accept": {"*/*"}}
	before := in.Clone()
	want := http.Header{"Authorization": {Placeholder}, "Set-Cookie": {Placeholder, Placeholder}, "Location": {"/p?token=" + Placeholder}, "Accept": {"*/*"}}
	if got := New().Header(in); !reflect.DeepEqual(got, want) {
		t.Errorf("got %v", got)
	}
	if !reflect.DeepEqual(in, before) {
		t.Errorf("the input changed: %v", in)
	}
}

type panicError struct{}

func (*panicError) Error() string { panic("boom") }

func TestError(t *testing.T) {
	r := New()
	var typedNil *url.Error
	cases := []struct {
		name string
		err  error
		want string
	}{
		{"nil", nil, ""},
		{"typed nil", typedNil, ""},
		{"plain", errors.New("boom"), "boom"},
		{"url error", &url.Error{Op: "Get", URL: "https://h/p?token=abc", Err: errors.New("EOF")}, `Get "https://h/p?token=[FILTERED]": EOF`},
		{"panics", &panicError{}, Placeholder},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := r.Error(c.err); got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

type status string

type masked string

func (masked) String() string { return "***" }

type panicJSON struct{ A int }

func (panicJSON) MarshalJSON() ([]byte, error) { panic("boom") }

type account struct {
	Name     string `json:"name"`
	Password string
	Hash     string `json:"-"`
}

func TestValue(t *testing.T) {
	r := New()
	now := time.Now()
	acc := account{Name: "ana", Password: "abc", Hash: "h4sh"}
	accJSON := json.RawMessage(`{"name":"ana","Password":"[FILTERED]"}`)
	cases := []struct {
		name string
		in   any
		want any
	}{
		{"nil", nil, nil},
		{"int", 7, 7},
		{"bool", true, true},
		{"time", now, now},
		{"duration", time.Second, time.Second},
		{"number", json.Number("12345678901234567890"), json.Number("12345678901234567890")},
		{"string", "token=abc", "token=[FILTERED]"},
		{"bytes", []byte(`{"token":"abc"}`), `{"token":"[FILTERED]"}`},
		{"named string", status("active"), "active"},
		{"string that masks itself", masked("abc"), "***"},
		{"error", errors.New("token=abc"), "token=[FILTERED]"},
		{"struct", acc, accJSON},
		{"struct pointer", &acc, accJSON},
		{"nil pointer", (*account)(nil), json.RawMessage(`null`)},
		{"map", map[string]any{"token": "abc", "url": "/p?a=1&token=abc"}, json.RawMessage(`{"token":"[FILTERED]","url":"/p?a=1&token=[FILTERED]"}`)},
		{"slice", []account{acc}, json.RawMessage(`[{"name":"ana","Password":"[FILTERED]"}]`)},
		{"raw json", json.RawMessage(`{"token":"abc"}`), json.RawMessage(`{"token":"[FILTERED]"}`)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := r.Value(c.in); !reflect.DeepEqual(got, c.want) {
				t.Errorf("got %T %s, want %T %s", got, got, c.want, c.want)
			}
		})
	}
}

func TestValue_DoesNotMutate(t *testing.T) {
	build := func() map[string]any {
		return map[string]any{"user": map[string]any{"password": "abc", "tags": []any{"a", map[string]any{"token": "x"}}}}
	}
	in := build()
	New().Value(in)
	if !reflect.DeepEqual(in, build()) {
		t.Errorf("the input changed: %v", in)
	}
}

func TestValue_Unserializable(t *testing.T) {
	type node struct{ Next *node }
	loop := &node{}
	loop.Next = loop
	for name, in := range map[string]any{
		"cycle":              loop,
		"channel":            make(chan int),
		"function":           func() {},
		"panic in marshaler": panicJSON{},
		"invalid raw json":   json.RawMessage(`{"token":"abc`),
	} {
		t.Run(name, func(t *testing.T) {
			if got := New().Value(in); got != Placeholder {
				t.Errorf("got %v", got)
			}
		})
	}
}

func TestValue_HidesJSONDashFields(t *testing.T) {
	got := fmt.Sprintf("%s", New().Value(account{Name: "ana", Hash: "h4sh"}))
	if strings.Contains(got, "h4sh") || !strings.Contains(got, "ana") {
		t.Errorf("got %s", got)
	}
}

// Logs often carry text sent by a client, so no input may take quadratic time.
// It compares sizes instead of using a fixed limit, which would depend on the machine.
func TestString_HostileInputIsLinear(t *testing.T) {
	r := New()
	clean := r.String
	cost := func(build func(size int) string, size int) time.Duration {
		in := build(size)
		best := time.Duration(math.MaxInt64)
		for range 3 {
			start := time.Now()
			clean(in)
			best = min(best, time.Since(start))
		}
		return best
	}
	check := func(name string, build func(size int) string) {
		t.Helper()
		const size = 8 << 10
		var small, large time.Duration
		for range 3 { // a busy machine can spoil a measure, but not all of them
			small, large = cost(build, size), cost(build, 8*size)
			// Linear is 8 times more and quadratic 64.
			if large <= 24*small+5*time.Millisecond {
				return
			}
		}
		t.Errorf("%q: 8 KB took %s and 64 KB took %s", name, small, large)
	}
	for _, unit := range []string{"token=", "://a:b", `"token":`, `"token":{`, `token="`, `\`, `"`, "=", `token=\"`, "token=a,",
		"token:", "token: ", "token: a ", "password= ", "authorization=a ", "cookie=a=", "Authorization: Bearer ", "Authorization: Digest a=", "x token: a b ",
		"x token: {", "x cookie: a=b ", `x token: "`, "x token: a\"b", "x token: Bearer\t"} {
		check(unit, func(size int) string { return strings.Repeat(unit, size/len(unit)) })
		check(unit+"… x", func(size int) string { return strings.Repeat(unit, size/len(unit)) + " x" })
	}
	check("nested brackets", func(size int) string {
		return strings.Repeat("token: {", size/11) + strings.Repeat("} y", size/11)
	})
	clean = r.URL
	for _, unit := range []string{"?a=", "?a=b#", "#a=", "?a=1&", "%3Fa%3D", "://a?b="} {
		check("url "+unit, func(size int) string { return "/?" + strings.Repeat(unit, size/len(unit)) })
	}
}

func TestURLNames_OnlyInURLs(t *testing.T) {
	r := New()
	if got := r.Query(url.Values{"code": {"abc"}}); got.Get("code") != Placeholder {
		t.Errorf("got %v", got)
	}
	// Outside a URL, code is how errors are told apart.
	for _, s := range []string{`{"code":"NOT_FOUND"}`, "code=NOT_FOUND&key=x"} {
		if got := r.Body([]byte(s)); got != s {
			t.Errorf("got %s", got)
		}
	}
}
