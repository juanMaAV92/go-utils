package validator_test

import (
	"errors"
	"fmt"

	apperrors "github.com/juanMaAV92/go-utils/errors"
	"github.com/juanMaAV92/go-utils/validator"
)

type NewUser struct {
	Email    string `json:"email" validate:"required,email"`
	Username string `json:"username" validate:"min=3"`
}

func Example() {
	v := validator.New() // one for the whole service
	err := v.Validate(NewUser{Username: "al"})
	if e, ok := errors.AsType[*apperrors.ErrorResponse](err); ok {
		fmt.Println(e.Code, e.Messages)
	}
	// Output: VALIDATION_FAILED [email is required username must be at least 3 characters]
}
