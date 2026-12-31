package redis

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
)

// encode stores strings and bytes as they are, and the rest as JSON.
func encode(value any) (any, error) {
	switch v := value.(type) {
	case nil:
		return nil, errors.New("redis: a value is required")
	case string, []byte:
		return v, nil
	}
	b, err := json.Marshal(value)
	if err != nil {
		return nil, &hiddenError{fmt.Sprintf("redis: a %T cannot be stored as JSON", value), []error{err}}
	}
	return b, nil
}

func decode[T any](stored string) (T, error) {
	var out T
	switch p := any(&out).(type) {
	case *string:
		*p = stored
		return out, nil
	case *[]byte:
		*p = []byte(stored)
		return out, nil
	case *bool: // version 2 stored them as 1 and 0
		if stored == "1" || stored == "0" {
			*p = stored == "1"
			return out, nil
		}
	}
	if err := json.Unmarshal([]byte(stored), &out); err != nil {
		var zero T
		// The cause may quote what was stored.
		return zero, &hiddenError{fmt.Sprintf("redis: the stored value is not a %s", reflect.TypeFor[T]()), []error{ErrCorrupt, err}}
	}
	return out, nil
}
