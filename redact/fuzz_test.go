package redact

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

const (
	marker = "ZQSECRETZQ"
	// markerCut detects a marker that was cut short.
	markerCut = "ZQSEC"
)

var fuzzKeys = []string{"password", "accessToken", "X-Api-Key", "client_secret", "Authorization", "DB_PASSWORD", "stripeApiKey"}

func fuzzKey(n uint8) string { return fuzzKeys[int(n)%len(fuzzKeys)] }

func FuzzString(f *testing.F) {
	for _, s := range []string{
		"", "login user=ana", `{"a":"b`, `body: {\"a\":\"b\"}`, `Get "https://u:p@h/p?a=1&b=2": EOF`,
		"it's", `x="`, `"token":`, `[{(`, `\`, "a=b; c=d,", "\xff\x00=", `authorization=`, `token={`,
	} {
		f.Add(s, uint8(0))
	}
	r := New()
	f.Fuzz(func(t *testing.T, noise string, key uint8) {
		if strings.Contains(noise, markerCut) {
			t.Skip()
		}
		_, _, _ = r.String(noise), r.Body([]byte(noise)), r.URL(noise)
		for _, in := range []string{
			noise + " " + fuzzKey(key) + "=" + marker,
			fuzzKey(key) + "=" + marker + " " + noise,
			noise + " " + fuzzKey(key) + `="` + marker + ` ` + marker + `"`,
			noise + ` {"` + fuzzKey(key) + `":"` + marker + `"} `,
			"/p?" + fuzzKey(key) + "=" + marker + "&" + noise,
			noise + "\n" + fuzzKey(key) + ": " + marker,
			noise + " X-Auth-Token: " + marker + " " + noise,
			noise + "\nAuthorization: Bearer " + marker + "\n" + noise,
			noise + " {" + fuzzKey(key) + ":" + marker + "}",
			noise + " " + fuzzKey(key) + "= " + marker,
		} {
			if out := r.String(in); strings.Contains(out, markerCut) {
				t.Errorf("String leaks\n in  %q\n out %q", in, out)
			}
		}
	})
}

func FuzzTruncatedJSON(f *testing.F) {
	f.Add("name", "ana", "msg", "hi", uint8(0), uint16(40))
	f.Add("a", "x\ny", "b", `q"uote\`, uint8(1), uint16(60))
	f.Add("url", "/p?a=1&b=2", "ñ", "<&>", uint8(2), uint16(300))
	f.Add("k:", "it's {[", "=", "a=b", uint8(3), uint16(90))
	r := New()
	f.Fuzz(func(t *testing.T, k1, v1, k2, v2 string, key uint8, cut uint16) {
		if strings.Contains(k1+v1+k2+v2, "ZQ") || !utf8.ValidString(k1+v1+k2+v2) {
			t.Skip()
		}
		name := fuzzKey(key)
		inner, err := json.Marshal(map[string]any{k1: v1, name: marker})
		if err != nil {
			t.Skip()
		}
		doc, err := json.Marshal([]any{
			map[string]any{k1: v1, name: marker, k2: v2},
			map[string]any{name: map[string]any{k1: marker, k2: []any{v2, marker}}},
			map[string]any{"text": "x\n" + name + "=" + marker + " y", "url": "/p?a=1&" + name + "=" + marker + "&b=2"},
			map[string]any{"nested": string(inner), k2: v2},
		})
		if err != nil {
			t.Skip()
		}
		if out := r.Body(doc); strings.Contains(out, markerCut) || !json.Valid([]byte(out)) {
			t.Errorf("Body leaks or breaks complete JSON\n in  %s\n out %s", doc, out)
		}
		short := doc[:int(cut)%len(doc)]
		for method, out := range map[string]string{"String": r.String(string(short)), "Body": r.Body(short)} {
			if strings.Contains(out, markerCut) {
				t.Errorf("%s leaks\n in  %s\n out %s", method, short, out)
			}
		}
	})
}

func FuzzValue(f *testing.F) {
	f.Add("name", "ana", int64(7), uint8(0))
	f.Add("a.b", "x=y\n\"z\"", int64(-1), uint8(1))
	f.Add("", "/p?a=1&b=2", int64(0), uint8(4))
	r := New()
	f.Fuzz(func(t *testing.T, k, v string, n int64, key uint8) {
		if strings.Contains(k+v, "ZQ") {
			t.Skip()
		}
		build := func() map[string]any {
			return map[string]any{
				k: v, "n": n,
				"list": []any{v, map[string]any{k: n, fuzzKey(key): marker}},
				"url":  "/p?" + fuzzKey(key) + "=" + marker,
				"deep": map[string]any{fuzzKey(key): []string{marker, v}},
			}
		}
		in := build()
		out, ok := r.Value(in).(json.RawMessage)
		if !ok || !json.Valid(out) || strings.Contains(string(out), markerCut) {
			t.Errorf("leaks or is not JSON: %s", out)
		}
		if !reflect.DeepEqual(in, build()) {
			t.Errorf("the input changed: %v", in)
		}
	})
}
