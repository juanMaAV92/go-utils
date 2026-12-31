package scheduler

import (
	"errors"
	"testing"

	"github.com/aws/smithy-go"
)

func TestTranslate_Conflict(t *testing.T) {
	conflict := &smithy.GenericAPIError{Code: "ConflictException", Message: "busy"}
	if err := translate("create", conflict); !errors.Is(err, ErrAlreadyExists) {
		t.Errorf("create: got %v", err)
	}
	for _, operation := range []string{"update", "delete"} { // two changes at once
		if err := translate(operation, conflict); errors.Is(err, ErrAlreadyExists) || !errors.Is(err, conflict) {
			t.Errorf("%s: got %v", operation, err)
		}
	}
}
