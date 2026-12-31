package errors_test

import (
	"encoding/json"
	stderrors "errors"
	"fmt"

	"github.com/juanMaAV92/go-utils/errors"
)

func Example() {
	cause := stderrors.New("duplicate key")
	err := errors.ErrConflict("the email is taken").WithCause(cause)
	body, _ := json.Marshal(err)
	fmt.Println(string(body))
	fmt.Println(stderrors.Is(err, cause))
	// Output:
	// {"code":"CONFLICT","messages":["the email is taken"]}
	// true
}
