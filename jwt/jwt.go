// Package jwt signs and validates tokens with RSA (RS256), with several public keys so
// that they can be rotated without rejecting the tokens in use.
package jwt

import (
	"crypto/rsa"
	"errors"
	"fmt"
	"time"

	gojwt "github.com/golang-jwt/jwt/v5"
)

// Claims is what a token says. Those of a service embed RegisteredClaims.
type Claims = gojwt.Claims

// RegisteredClaims are the standard ones: issuer, audience, expiration and so on. If the
// struct that embeds it has a method Validate() error, it is called too.
type RegisteredClaims = gojwt.RegisteredClaims

const minBits = 2048

// TokenService signs and validates. It is safe for concurrent use.
type TokenService struct {
	private  *rsa.PrivateKey
	public   *rsa.PublicKey
	keyID    string
	others   map[string]*rsa.PublicKey
	issuer   string
	audience string
	leeway   time.Duration
}

// Option configures New.
type Option func(*TokenService) error

// WithKeyID names the main key. The tokens say with which key they were signed (kid).
func WithKeyID(kid string) Option {
	return func(s *TokenService) error {
		if kid == "" {
			return errors.New("jwt: the key id is empty")
		}
		s.keyID = kid
		return nil
	}
}

// WithPublicKeys accepts tokens signed with other keys too, by their key id. The main
// public key, if there is one, needs WithKeyID. To rotate a
// key: accept the new one everywhere, sign with it, and once the last token of the old
// one has expired, remove the old one.
func WithPublicKeys(pemByKeyID map[string]string) Option {
	return func(s *TokenService) error {
		for kid, text := range pemByKeyID {
			if kid == "" {
				return errors.New("jwt: the key id is empty")
			}
			key, err := parsePublic(text)
			if err != nil {
				return fmt.Errorf("jwt: public key %q: %w", kid, err)
			}
			if s.others == nil {
				s.others = map[string]*rsa.PublicKey{}
			}
			s.others[kid] = key
		}
		return nil
	}
}

// WithAudience requires it when validating, and puts it in RegisteredClaims.
func WithAudience(audience string) Option {
	return func(s *TokenService) error { s.audience = audience; return nil }
}

// WithLeeway accepts clocks that differ by up to d. It is 0 by default.
func WithLeeway(d time.Duration) Option {
	return func(s *TokenService) error {
		if d < 0 {
			return errors.New("jwt: the leeway cannot be negative")
		}
		s.leeway = d
		return nil
	}
}

// New creates a TokenService. A service that only validates needs no private key, and
// one that only signs needs no public one. issuer may be empty, and then it is not
// checked.
func New(privateKeyPEM, publicKeyPEM, issuer string, opts ...Option) (*TokenService, error) {
	s := &TokenService{issuer: issuer}
	if privateKeyPEM != "" {
		key, err := gojwt.ParseRSAPrivateKeyFromPEM([]byte(privateKeyPEM))
		if err != nil {
			return nil, errors.New("jwt: the private key is not a valid RSA key in PEM")
		}
		if key.N.BitLen() < minBits {
			return nil, fmt.Errorf("jwt: the private key has %d bits, less than %d", key.N.BitLen(), minBits)
		}
		s.private = key
	}
	if publicKeyPEM != "" {
		key, err := parsePublic(publicKeyPEM)
		if err != nil {
			return nil, fmt.Errorf("jwt: public key: %w", err)
		}
		s.public = key
	}
	for _, opt := range opts {
		if err := opt(s); err != nil {
			return nil, err
		}
	}
	if _, repeated := s.others[s.keyID]; repeated {
		return nil, fmt.Errorf("jwt: the key id %q is repeated", s.keyID)
	}
	if s.public != nil && s.keyID == "" && len(s.others) > 0 {
		return nil, errors.New("jwt: WithPublicKeys needs WithKeyID for the main key, or its tokens would be rejected")
	}
	if s.private == nil && s.public == nil && len(s.others) == 0 {
		return nil, errors.New("jwt: a key is required")
	}
	if s.private != nil && s.public != nil && !s.private.PublicKey.Equal(s.public) {
		return nil, errors.New("jwt: the public key is not the one of the private key")
	}
	return s, nil
}

func parsePublic(text string) (*rsa.PublicKey, error) {
	key, err := gojwt.ParseRSAPublicKeyFromPEM([]byte(text))
	if err != nil {
		return nil, errors.New("not a valid RSA key in PEM")
	}
	if key.N.BitLen() < minBits {
		return nil, fmt.Errorf("it has %d bits, less than %d", key.N.BitLen(), minBits)
	}
	return key, nil
}

// RegisteredClaims returns those of a token that lasts for expiry from now, with the
// issuer and the audience of the service.
func (s *TokenService) RegisteredClaims(expiry time.Duration) RegisteredClaims {
	now := time.Now()
	c := RegisteredClaims{
		Issuer: s.issuer, IssuedAt: gojwt.NewNumericDate(now), ExpiresAt: gojwt.NewNumericDate(now.Add(expiry)),
	}
	if s.audience != "" {
		c.Audience = gojwt.ClaimStrings{s.audience}
	}
	return c
}

// GenerateToken signs claims with the private key. It does not fill them: start from
// RegisteredClaims.
func (s *TokenService) GenerateToken(claims Claims) (string, error) {
	if s.private == nil {
		return "", errors.New("jwt: a private key is required to sign")
	}
	token := gojwt.NewWithClaims(gojwt.SigningMethodRS256, claims)
	if s.keyID != "" {
		token.Header["kid"] = s.keyID
	}
	out, err := token.SignedString(s.private)
	if err != nil {
		return "", fmt.Errorf("jwt: sign: %w", err)
	}
	return out, nil
}

// ValidateToken checks the signature, the dates, the issuer and the audience of a token
// and returns its claims:
//
//	claims, err := jwt.ValidateToken[MyClaims](tokens, text)
//
// A token without expiration is not valid. The error of a bad token is ErrInvalid.
func ValidateToken[T any, C interface {
	*T
	Claims
}](s *TokenService, token string) (C, error) {
	return validate[T, C](s, token, false)
}

// ValidateTokenIgnoringExpiration is ValidateToken, but accepts a token that has already
// expired. It is for renewing it.
func ValidateTokenIgnoringExpiration[T any, C interface {
	*T
	Claims
}](s *TokenService, token string) (C, error) {
	return validate[T, C](s, token, true)
}

func validate[T any, C interface {
	*T
	Claims
}](s *TokenService, token string, expired bool) (C, error) {
	if s.public == nil && len(s.others) == 0 {
		return nil, errors.New("jwt: a public key is required to validate")
	}
	claims := C(new(T))
	// The claims are validated apart, because the time depends on them.
	parser := gojwt.NewParser(gojwt.WithValidMethods([]string{gojwt.SigningMethodRS256.Alg()}), gojwt.WithoutClaimsValidation())
	if _, err := parser.ParseWithClaims(token, claims, s.key); err != nil {
		return nil, reject(err)
	}
	err := s.check(claims, time.Now())
	if errors.Is(err, gojwt.ErrTokenExpired) {
		// Was it right at the last moment in which it was in force?
		exp, _ := claims.GetExpirationTime()
		if other := s.check(claims, exp.Add(-time.Nanosecond)); other != nil || expired {
			err = other
		}
	}
	if err != nil {
		return nil, reject(errors.Join(gojwt.ErrTokenInvalidClaims, err))
	}
	return claims, nil
}

// check validates the claims as if it were now.
func (s *TokenService) check(claims Claims, now time.Time) error {
	opts := []gojwt.ParserOption{
		gojwt.WithExpirationRequired(), gojwt.WithLeeway(s.leeway), gojwt.WithTimeFunc(func() time.Time { return now }),
	}
	if s.issuer != "" {
		opts = append(opts, gojwt.WithIssuer(s.issuer))
	}
	if s.audience != "" {
		opts = append(opts, gojwt.WithAudience(s.audience))
	}
	return gojwt.NewValidator(opts...).Validate(claims)
}

// key finds the key of a token. It never tries several: that would hide a bad rotation.
func (s *TokenService) key(token *gojwt.Token) (any, error) {
	header, has := token.Header["kid"]
	named := s.keyID != "" || len(s.others) > 0
	if has && named {
		kid, _ := header.(string)
		if key := s.others[kid]; key != nil {
			return key, nil
		}
		if kid == "" || kid != s.keyID {
			return nil, ErrUnknownKey
		}
	}
	if s.public == nil {
		return nil, ErrUnknownKey
	}
	return s.public, nil
}
