package jwt_test

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/juanMaAV92/go-utils/jwt"
)

type Claims struct {
	jwt.RegisteredClaims
	Roles []string `json:"roles"`
}

func Example() {
	private, public := newKey()
	tokens, err := jwt.New(private, public, "auth", jwt.WithKeyID("2027-01"))
	if err != nil {
		log.Fatal(err)
	}
	text, err := tokens.GenerateToken(&Claims{RegisteredClaims: tokens.RegisteredClaims(time.Hour), Roles: []string{"admin"}})
	if err != nil {
		log.Fatal(err)
	}
	claims, err := jwt.ValidateToken[Claims](tokens, text)
	fmt.Println(claims.Roles, err)
	// Output: [admin] <nil>
}

func ExampleWithPublicKeys() {
	oldPrivate, oldPublic := newKey()
	newPrivate, newPublic := newKey()
	before, err := jwt.New(oldPrivate, oldPublic, "auth", jwt.WithKeyID("old"))
	if err != nil {
		log.Fatal(err)
	}
	text, err := before.GenerateToken(&Claims{RegisteredClaims: before.RegisteredClaims(time.Hour)})
	if err != nil {
		log.Fatal(err)
	}

	during, err := jwt.New(newPrivate, newPublic, "auth", jwt.WithKeyID("new"), jwt.WithPublicKeys(map[string]string{"old": oldPublic}))
	if err != nil {
		log.Fatal(err)
	}
	_, err = jwt.ValidateToken[Claims](during, text)
	fmt.Println("during:", err)

	after, err := jwt.New(newPrivate, newPublic, "auth", jwt.WithKeyID("new"))
	if err != nil {
		log.Fatal(err)
	}
	_, err = jwt.ValidateToken[Claims](after, text)
	fmt.Println("after:", errors.Is(err, jwt.ErrUnknownKey))
	// Output:
	// during: <nil>
	// after: true
}

func newKey() (private, public string) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		log.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		log.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})),
		string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
}
