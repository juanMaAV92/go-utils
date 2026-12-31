package jwt

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	gojwt "github.com/golang-jwt/jwt/v5"
)

type pair struct {
	key             *rsa.PrivateKey
	private, public string
}

func newPair(bits int) pair {
	key, err := rsa.GenerateKey(rand.Reader, bits)
	if err != nil {
		panic(err)
	}
	private := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		panic(err)
	}
	return pair{key, string(private), string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))}
}

var keys = sync.OnceValue(func() [2]pair { return [2]pair{newPair(2048), newPair(2048)} })

type claims struct {
	RegisteredClaims
	Role string `json:"role"`
}

var errRole = errors.New("no role")

func (c *claims) Validate() error {
	if c.Role == "" {
		return errRole
	}
	return nil
}

func service(t *testing.T, private, public string, opts ...Option) *TokenService {
	t.Helper()
	s, err := New(private, public, "me", opts...)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func sign(t *testing.T, s *TokenService, c claims) string {
	t.Helper()
	token, err := s.GenerateToken(&c)
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func TestToken_RoundTrip(t *testing.T) {
	a := keys()[0]
	s := service(t, a.private, a.public, WithKeyID("a"), WithAudience("api"))
	c := claims{s.RegisteredClaims(time.Hour), "admin"}
	c.Subject = "u1"
	token := sign(t, s, c)
	got, err := ValidateToken[claims](s, token)
	if err != nil {
		t.Fatal(err)
	}
	if got.Role != "admin" || got.Subject != "u1" || got.Issuer != "me" || len(got.Audience) != 1 || got.Audience[0] != "api" {
		t.Errorf("got %+v", got)
	}
	parsed, _, err := gojwt.NewParser().ParseUnverified(token, &claims{})
	if err != nil || parsed.Header["kid"] != "a" || parsed.Header["alg"] != "RS256" {
		t.Errorf("got %v, %v", parsed.Header, err)
	}
	if left := time.Until(got.ExpiresAt.Time); left > time.Hour || left < 59*time.Minute {
		t.Errorf("it expires in %s", left)
	}
}

func TestValidate_Rotation(t *testing.T) {
	a, b := keys()[0], keys()[1]
	before := service(t, a.private, a.public, WithKeyID("a"))
	during := service(t, b.private, b.public, WithKeyID("b"), WithPublicKeys(map[string]string{"a": a.public}))
	after := service(t, b.private, b.public, WithKeyID("b"))
	old := sign(t, before, claims{before.RegisteredClaims(time.Hour), "x"})
	recent := sign(t, during, claims{during.RegisteredClaims(time.Hour), "x"})
	for name, token := range map[string]string{"old": old, "new": recent} {
		if _, err := ValidateToken[claims](during, token); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := ValidateToken[claims](after, recent); err != nil {
		t.Error(err)
	}
	if _, err := ValidateToken[claims](after, old); !errors.Is(err, ErrUnknownKey) || !errors.Is(err, ErrInvalid) {
		t.Errorf("got %v", err)
	}
	onlyExtra := service(t, "", "", WithPublicKeys(map[string]string{"a": a.public}))
	if _, err := ValidateToken[claims](onlyExtra, old); err != nil {
		t.Errorf("without a main key: %v", err)
	}
}

// raw signs with any method and header.
func raw(t *testing.T, method gojwt.SigningMethod, key any, kid any, c gojwt.Claims) string {
	t.Helper()
	token := gojwt.NewWithClaims(method, c)
	if kid != nil {
		token.Header["kid"] = kid
	}
	out, err := token.SignedString(key)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestValidate_Rejects(t *testing.T) {
	a, b := keys()[0], keys()[1]
	s := service(t, a.private, a.public, WithKeyID("a"), WithAudience("api"))
	with := func(change func(*claims)) claims {
		c := claims{s.RegisteredClaims(time.Hour), "x"}
		change(&c)
		return c
	}
	at := func(d time.Duration) *gojwt.NumericDate { return gojwt.NewNumericDate(time.Now().Add(d)) }
	good := with(func(*claims) {})
	if _, err := ValidateToken[claims](s, raw(t, gojwt.SigningMethodRS256, a.key, "a", good)); err != nil {
		t.Fatalf("the good one: %v", err)
	}
	expired := sign(t, s, with(func(c *claims) { c.ExpiresAt = at(-time.Minute) }))
	expiredElsewhere := sign(t, s, with(func(c *claims) { c.ExpiresAt, c.Issuer = at(-time.Minute), "other" }))
	tokens := map[string]string{
		"expired":             expired,
		"expired and issuer":  expiredElsewhere,
		"not yet":             sign(t, s, with(func(c *claims) { c.NotBefore = at(time.Minute) })),
		"issuer":              sign(t, s, with(func(c *claims) { c.Issuer = "other" })),
		"audience":            sign(t, s, with(func(c *claims) { c.Audience = gojwt.ClaimStrings{"other"} })),
		"no audience":         sign(t, s, with(func(c *claims) { c.Audience = nil })),
		"no expiration":       sign(t, s, with(func(c *claims) { c.ExpiresAt = nil })),
		"own validation":      sign(t, s, with(func(c *claims) { c.Role = "" })),
		"signature":           raw(t, gojwt.SigningMethodRS256, b.key, "a", good),
		"unknown kid":         raw(t, gojwt.SigningMethodRS256, a.key, "z", good),
		"kid is not a string": raw(t, gojwt.SigningMethodRS256, a.key, 7, good),
		"none":                raw(t, gojwt.SigningMethodNone, gojwt.UnsafeAllowNoneSignatureType, "a", good),
		"HS256 with the PEM":  raw(t, gojwt.SigningMethodHS256, []byte(a.public), "a", good),
		"RS512":               raw(t, gojwt.SigningMethodRS512, a.key, "a", good),
		"PS256":               raw(t, gojwt.SigningMethodPS256, a.key, "a", good),
		"text":                "hunter2",
		"three parts":         "hunter2.hunter2.hunter2",
		"empty":               "",
	}
	for name, token := range tokens {
		got, err := ValidateToken[claims](s, token)
		if !errors.Is(err, ErrInvalid) || got != nil {
			t.Errorf("%s: got %v, %v", name, got, err)
		}
		if errors.Is(err, ErrExpired) != (name == "expired") {
			t.Errorf("%s: ErrExpired is only for one that was good: %v", name, err)
		}
		if errors.Is(err, ErrUnknownKey) != strings.Contains(name, "kid") {
			t.Errorf("%s: got %v", name, err)
		}
	}
	if _, err := ValidateToken[claims](s, tokens["own validation"]); !errors.Is(err, errRole) {
		t.Errorf("the cause is lost: %v", err)
	}
	if _, err := ValidateToken[claims](service(t, a.private, a.public, WithAudience("api"), WithLeeway(2*time.Minute)), expired); err != nil {
		t.Errorf("within the leeway: %v", err)
	}
}

func TestValidate_WithoutKeyID(t *testing.T) {
	a, b := keys()[0], keys()[1]
	s := service(t, "", a.public, WithKeyID("a"), WithPublicKeys(map[string]string{"b": b.public}))
	c := claims{s.RegisteredClaims(time.Hour), "x"}
	if _, err := ValidateToken[claims](s, raw(t, gojwt.SigningMethodRS256, a.key, nil, c)); err != nil {
		t.Errorf("the main key: %v", err)
	}
	if _, err := ValidateToken[claims](s, raw(t, gojwt.SigningMethodRS256, b.key, nil, c)); !errors.Is(err, ErrInvalid) {
		t.Errorf("another key: got %v", err)
	}
	// A service that names no key does not look at the kid, as before there were several.
	plain := service(t, "", a.public)
	if _, err := ValidateToken[claims](plain, raw(t, gojwt.SigningMethodRS256, a.key, "whatever", c)); err != nil {
		t.Errorf("a service without key ids: %v", err)
	}
}

func TestIgnoringExpiration(t *testing.T) {
	a := keys()[0]
	s := service(t, a.private, a.public, WithAudience("api"))
	try := func(change func(*claims)) error {
		c := claims{s.RegisteredClaims(-time.Hour), "x"}
		change(&c)
		_, err := ValidateTokenIgnoringExpiration[claims](s, sign(t, s, c))
		return err
	}
	if err := try(func(*claims) {}); err != nil {
		t.Errorf("an expired one: %v", err)
	}
	if err := try(func(c *claims) { c.ExpiresAt = gojwt.NewNumericDate(time.Now().Add(time.Hour)) }); err != nil {
		t.Errorf("one in force: %v", err)
	}
	for name, change := range map[string]func(*claims){
		"issuer":        func(c *claims) { c.Issuer = "other" },
		"audience":      func(c *claims) { c.Audience = nil },
		"no expiration": func(c *claims) { c.ExpiresAt = nil },
		"validate":      func(c *claims) { c.Role = "" },
		"not yet": func(c *claims) {
			c.ExpiresAt = gojwt.NewNumericDate(time.Now().Add(2 * time.Hour))
			c.NotBefore = gojwt.NewNumericDate(time.Now().Add(time.Hour))
		},
	} {
		if err := try(change); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	other := raw(t, gojwt.SigningMethodRS256, keys()[1].key, nil, claims{s.RegisteredClaims(-time.Hour), "x"})
	if _, err := ValidateTokenIgnoringExpiration[claims](s, other); !errors.Is(err, ErrInvalid) {
		t.Errorf("signature: got %v", err)
	}
}

func TestNew_Rejects(t *testing.T) {
	a, small := keys()[0], newPair(1024)
	damaged := strings.Replace(a.private, "\n", "\nhunter2", 1)
	for name, build := range map[string]func() (*TokenService, error){
		"no keys":         func() (*TokenService, error) { return New("", "", "me") },
		"damaged private": func() (*TokenService, error) { return New(damaged, "", "me") },
		"damaged public":  func() (*TokenService, error) { return New("", "hunter2", "me") },
		"damaged extra": func() (*TokenService, error) {
			return New("", a.public, "me", WithPublicKeys(map[string]string{"b": "hunter2"}))
		},
		"small private": func() (*TokenService, error) { return New(small.private, "", "me") },
		"small public":  func() (*TokenService, error) { return New("", small.public, "me") },
		"small extra": func() (*TokenService, error) {
			return New("", a.public, "me", WithPublicKeys(map[string]string{"b": small.public}))
		},
		"empty kid": func() (*TokenService, error) { return New("", a.public, "me", WithKeyID("")) },
		"empty extra kid": func() (*TokenService, error) {
			return New("", a.public, "me", WithPublicKeys(map[string]string{"": a.public}))
		},
		"repeated kid": func() (*TokenService, error) {
			return New("", a.public, "me", WithKeyID("a"), WithPublicKeys(map[string]string{"a": a.public}))
		},
		"pair that differs": func() (*TokenService, error) { return New(a.private, keys()[1].public, "me") },
		"negative leeway":   func() (*TokenService, error) { return New("", a.public, "me", WithLeeway(-1)) },
	} {
		s, err := build()
		if err == nil || s != nil {
			t.Errorf("%s: it was accepted", name)
		} else if strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestOneSide(t *testing.T) {
	a := keys()[0]
	signer, reader := service(t, a.private, ""), service(t, "", a.public)
	token := sign(t, signer, claims{signer.RegisteredClaims(time.Hour), "x"})
	if _, err := ValidateToken[claims](reader, token); err != nil {
		t.Error(err)
	}
	if _, err := reader.GenerateToken(claims{}); err == nil {
		t.Error("it signed without a private key")
	}
	if _, err := ValidateToken[claims](signer, token); err == nil || errors.Is(err, ErrInvalid) {
		t.Errorf("a service that cannot validate is not a bad token: %v", err)
	}
}

func TestErrors_HideTheToken(t *testing.T) {
	a := keys()[0]
	s := service(t, a.private, a.public)
	payload := base64.RawURLEncoding.EncodeToString([]byte(`{"iss":"me","exp":99999999999,"born":"hunter2"}`))
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256"}`))
	type dated struct {
		RegisteredClaims
		Born time.Time `json:"born"`
	}
	_, err := ValidateToken[dated](s, header+"."+payload+".x")
	if !errors.Is(err, ErrInvalid) || strings.Contains(err.Error(), "hunter2") || strings.Contains(err.Error(), payload) {
		t.Errorf("got %v", err)
	}
	if !errors.Is(err, gojwt.ErrTokenMalformed) {
		t.Errorf("the cause is lost: %v", err)
	}
}

func TestNew_PublicKeysNeedTheMainID(t *testing.T) {
	a, b := keys()[0], keys()[1]
	others := WithPublicKeys(map[string]string{"b": b.public})
	if _, err := New("", a.public, "me", others); err == nil || !strings.Contains(err.Error(), "WithKeyID") {
		t.Errorf("the tokens of the main key would be rejected: got %v", err)
	}
	if _, err := New("", "", "me", others); err != nil {
		t.Errorf("without a main key: %v", err)
	}
}

func TestValidate_ExpiredAndSomethingElse(t *testing.T) {
	a := keys()[0]
	s := service(t, a.private, a.public)
	c := claims{s.RegisteredClaims(-time.Minute), ""}
	if _, err := ValidateToken[claims](s, sign(t, s, c)); !errors.Is(err, ErrInvalid) || errors.Is(err, ErrExpired) {
		t.Errorf("got %v", err)
	}
	c.Role = "x"
	if _, err := ValidateToken[claims](s, sign(t, s, c)); !errors.Is(err, ErrExpired) {
		t.Errorf("got %v", err)
	}
}
