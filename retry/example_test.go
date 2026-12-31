package retry_test

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/juanMaAV92/go-utils/retry"
)

func ExampleDo() {
	busy := errors.New("busy")
	calls := 0
	got, err := retry.Do(context.Background(), retry.Policy{
		BaseDelay: time.Millisecond,
		Retryable: func(err error) bool { return errors.Is(err, busy) },
	}, func(context.Context) (string, error) {
		if calls++; calls < 3 {
			return "", busy
		}
		return "done", nil
	})
	fmt.Println(got, err, calls)
	// Output: done <nil> 3
}
