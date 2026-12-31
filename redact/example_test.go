package redact_test

import (
	"fmt"

	"github.com/juanMaAV92/go-utils/redact"
)

func Example() {
	r := redact.New("email") // the default names, and yours
	fmt.Println(r.String("login password=abc user=ana"))
	fmt.Println(r.URL("https://h/p?token=abc&q=1"))
	fmt.Println(r.String(`{"email":"ana@example.com","id":7}`))
	// Output:
	// login password=[FILTERED] user=ana
	// https://h/p?token=[FILTERED]&q=1
	// {"email":"[FILTERED]","id":7}
}
