package redact

import "testing"

// Compound names follow the "<PREFIX>_PASSWORD" convention of this library.
func TestIsSensitive_CompoundNames(t *testing.T) {
	r := New("email")
	for _, k := range []string{
		"db_password", "DB_PASSWORD", "userPassword", "DBPassword", "dbpassword", "X-Auth-Token", "X-Vault-Token",
		"stripe_api_key", "githubClientSecret", "HTTPToken", "añoPassword", "a_very_long_prefix_that_is_longer_than_the_sixty_four_byte_buffer_password",
		"jwt", "passphrase", "credentials", "password_hash",
	} {
		if !r.IsSensitive(k) {
			t.Errorf("%q should be sensitive", k)
		}
	}
	for _, k := range []string{"token_count", "max_tokens", "tokenizer", "secretary", "password_length", "author", "broken", "user_email", "keyboard"} {
		if r.IsSensitive(k) {
			t.Errorf("%q should not be sensitive", k)
		}
	}
}

func TestString_CompoundNames(t *testing.T) {
	r := New()
	for in, want := range map[string]string{
		`DB_PASSWORD=hunter2 DB_HOST=h`:     `DB_PASSWORD=[FILTERED] DB_HOST=h`,
		`{"userPassword":"hunter2","id":1}`: `{"userPassword":"[FILTERED]","id":1}`,
	} {
		if got := r.String(in); got != want {
			t.Errorf("\n in   %s\n got  %s\n want %s", in, got, want)
		}
	}
}

func TestString_UnquotedColon(t *testing.T) {
	r := New()
	cases := []struct{ name, in, want string }{
		{"header", "Authorization: Bearer hunter2", "Authorization: [FILTERED]"},
		{"header dump", "Host: h\r\nAuthorization: Bearer hunter2\r\nX-Api-Key: hunter2\r\nAccept: */*", "Host: h\r\nAuthorization: [FILTERED]\r\nX-Api-Key: [FILTERED]\r\nAccept: */*"},
		{"header in a sentence", "sent X-Api-Key: hunter2 to h", "sent X-Api-Key: [FILTERED] to h"},
		{"lowercase header in a sentence", "sent authorization: Bearer hunter2 to h", "sent authorization: [FILTERED] to h"},
		{"digest", `Authorization: Digest username="u", response="hunter2"`, "Authorization: [FILTERED]"},
		{"aws", "Authorization: AWS4-HMAC-SHA256 Credential=AK/x, SignedHeaders=host, Signature=hunter2\nHost: h", "Authorization: [FILTERED]\nHost: h"},
		{"cookies", "Cookie: a=hunter1; sid=hunter2\nHost: h", "Cookie: [FILTERED]\nHost: h"},
		{"curl", `curl -H "Authorization: Bearer hunter2" https://h`, `curl -H "Authorization: [FILTERED]" https://h`},
		{"curl with single quotes", `curl -H 'X-Api-Key: hunter2' https://h`, `curl -H 'X-Api-Key: [FILTERED]' https://h`},
		{"go map", "map[Accept:[*/*] Authorization:[Bearer hunter2] Host:[h]]", "map[Accept:[*/*] Authorization:[FILTERED] Host:[h]]"},
		{"go struct", "cfg {Host:h Password:hunter2 Port:1}", "cfg {Host:h Password:[FILTERED] Port:1}"},
		{"last go field", "cfg &{Host:h Password:hunter2}", "cfg &{Host:h Password:[FILTERED]}"},
		{"yaml", "db:\n  host: h\n  password: hunter2\n  port: 1", "db:\n  host: h\n  password: [FILTERED]\n  port: 1"},
		{"quoted yaml", `password: "hunter2 x" id: 1`, `password: [FILTERED] id: 1`},
		{"truncated json text", `{"msg":"x\nAuthorization: Bearer hunter2","y":"`, `{"msg":"x\nAuthorization: [FILTERED]","y":"`},
		{"prose", "invalid token: expired", "invalid token: expired"},
		{"prose with a compound name", "invalid refresh_token: expired", "invalid refresh_token: expired"},
		{"error prefix", "jwt: token is expired", "jwt: token is expired"},
		{"validation", "password: must have 8 characters", "password: must have 8 characters"},
		{"wrapped error", "login: token: expired", "login: token: expired"},
		{"no value", "token:", "token:"},
		{"value in the next line", "token:\n  a: 1", "token:\n  a: 1"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := r.String(c.in)
			if got != c.want {
				t.Errorf("\n in   %q\n got  %q\n want %q", c.in, got, c.want)
			}
			if again := r.String(got); again != got {
				t.Errorf("not idempotent: %q -> %q", got, again)
			}
		})
	}
}

// A placeholder beside the secret looks safe and is not.
func TestString_SecretBesidePlaceholder(t *testing.T) {
	r := New()
	for in, want := range map[string]string{
		`password= hunter2 x=1`:              `password= [FILTERED] x=1`,
		`password= user=ana`:                 `password=[FILTERED] user=ana`,
		`token= aHVudGVy== x=1`:              `token= [FILTERED] x=1`,
		`authorization=Token hunter2 x=1`:    `authorization=[FILTERED] x=1`,
		`authorization=Token aHVudGVy== x=1`: `authorization=[FILTERED] x=1`,
		`authorization=hunter2 user=ana`:     `authorization=[FILTERED] user=ana`,
		`authorization=abc user=ana`:         `authorization=[FILTERED] user=ana`,
		"cookie=a=hunter1; sid=hunter2\nx=1": "cookie=[FILTERED]\nx=1",
	} {
		if got := r.String(in); got != want {
			t.Errorf("\n in   %q\n got  %q\n want %q", in, got, want)
		}
	}
}
