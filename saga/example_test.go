package saga_test

import (
	"context"
	"errors"
	"fmt"

	"github.com/juanMaAV92/go-utils/saga"
)

func ExampleRun() {
	err := saga.Run(context.Background(), "link-account", nil, func(s *saga.Saga) error {
		key := "attempt-1" // it identifies this attempt in the other service
		_, err := saga.Do(s, "create-account",
			func(context.Context) (string, error) { fmt.Println("create", key); return "acc-1", nil },
			func(context.Context, string, error) error { fmt.Println("delete", key); return nil },
		)
		if err != nil {
			return err
		}
		return errors.New("the database is down")
	})
	fmt.Println(err)
	// Output:
	// create attempt-1
	// delete attempt-1
	// the database is down
}
