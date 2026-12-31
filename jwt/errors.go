package jwt

import (
	"errors"

	gojwt "github.com/golang-jwt/jwt/v5"
)

// Errors of a rejected token, for errors.Is. ErrExpired and ErrUnknownKey are also
// ErrInvalid. They do not come from a badly configured service.
var (
	ErrInvalid    = errors.New("jwt: invalid token")
	ErrExpired    = errors.New("jwt: expired token")  // its signature, issuer and audience are right
	ErrUnknownKey = errors.New("jwt: unknown key id") // signed with a key that is not here, perhaps retired
)

// rejection has a cause whose text may quote the token.
type rejection struct {
	text  string
	cause []error
}

func (e *rejection) Error() string   { return e.text }
func (e *rejection) Unwrap() []error { return e.cause }

// reasons are ordered: the first one that matches is shown.
var reasons = []error{
	gojwt.ErrTokenMalformed, gojwt.ErrTokenSignatureInvalid, gojwt.ErrTokenInvalidIssuer, gojwt.ErrTokenInvalidAudience,
	gojwt.ErrTokenRequiredClaimMissing, gojwt.ErrTokenNotValidYet, gojwt.ErrTokenExpired,
	gojwt.ErrTokenInvalidClaims, gojwt.ErrTokenUnverifiable,
}

func reject(err error) error {
	if errors.Is(err, ErrUnknownKey) {
		return &rejection{ErrUnknownKey.Error(), []error{ErrInvalid, err}}
	}
	for _, reason := range reasons {
		if !errors.Is(err, reason) {
			continue
		}
		if reason == gojwt.ErrTokenExpired {
			return &rejection{ErrExpired.Error(), []error{ErrInvalid, ErrExpired, err}}
		}
		return &rejection{ErrInvalid.Error() + ": " + reason.Error(), []error{ErrInvalid, err}}
	}
	return &rejection{ErrInvalid.Error(), []error{ErrInvalid, err}}
}
