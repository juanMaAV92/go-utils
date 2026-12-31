package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestRealIP_Table(t *testing.T) {
	const xff = "X-Forwarded-For"
	for name, c := range map[string]struct {
		trusted []string
		remote  string
		headers []string
		want    string
	}{
		"no proxies declared":     {nil, "10.0.0.5:1", []string{"1.1.1.1"}, "10.0.0.5"},
		"connection not trusted":  {[]string{"10.0.0.0/8"}, "3.3.3.3:1", []string{"1.1.1.1"}, "3.3.3.3"},
		"first untrusted":         {[]string{"10.0.0.0/8"}, "10.0.0.9:1", []string{"1.1.1.1, 2.2.2.2, 10.0.0.5"}, "2.2.2.2"},
		"several headers":         {[]string{"10.0.0.0/8"}, "10.0.0.9:1", []string{"1.1.1.1", "2.2.2.2, 10.0.0.5"}, "2.2.2.2"},
		"unreadable value":        {[]string{"10.0.0.0/8"}, "10.0.0.9:1", []string{"1.1.1.1, xx, 10.0.0.5"}, "10.0.0.5"},
		"all trusted":             {[]string{"10.0.0.0/8"}, "10.0.0.9:1", []string{"10.0.0.1, 10.0.0.2"}, "10.0.0.1"},
		"no header":               {[]string{"10.0.0.0/8"}, "10.0.0.9:1", nil, "10.0.0.9"},
		"IPv4 inside IPv6":        {[]string{"10.0.0.0/8"}, "[::ffff:10.0.0.9]:1", []string{"2.2.2.2, ::ffff:10.0.0.5"}, "2.2.2.2"},
		"single address and port": {[]string{"10.0.0.9"}, "10.0.0.9:1", []string{"2.2.2.2:5555"}, "2.2.2.2"},
		"IPv6":                    {[]string{"10.0.0.0/8"}, "10.0.0.9:1", []string{"[2001:db8::1]:80"}, "2001:db8::1"},
		"no connection address":   {[]string{"10.0.0.0/8"}, "", []string{"1.1.1.1"}, "invalid IP"},
	} {
		t.Run(name, func(t *testing.T) {
			trusted, err := ParsePrefixes(c.trusted)
			if err != nil {
				t.Fatal(err)
			}
			var got string
			h := RealIP(trusted)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = ClientIP(r).String() }))
			r := httptest.NewRequest("GET", "/", nil)
			r.RemoteAddr = c.remote
			r.Header[xff] = c.headers
			h.ServeHTTP(httptest.NewRecorder(), r)
			if got != c.want {
				t.Errorf("got %s, want %s", got, c.want)
			}
		})
	}
}

func TestParsePrefixes_Invalid(t *testing.T) {
	for _, in := range []string{"10.0.0.0/99", "x", ""} {
		if _, err := ParsePrefixes([]string{in}); err == nil {
			t.Errorf("%q must fail", in)
		}
	}
}
