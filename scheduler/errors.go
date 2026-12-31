package scheduler

import (
	"errors"

	"github.com/juanMaAV92/go-utils/internal/awsclient"
)

// Errors of an operation, for errors.Is. They are not logged as failures.
var (
	// ErrNotFound means that there is no such schedule, perhaps because it has already
	// run, or no such group.
	ErrNotFound      = errors.New("scheduler: schedule not found")
	ErrAlreadyExists = errors.New("scheduler: the schedule already exists")
)

func translate(operation string, err error) error {
	switch awsclient.Code(err) {
	case "ResourceNotFoundException":
		return ErrNotFound
	case "ConflictException":
		return ErrAlreadyExists
	}
	return awsclient.Error("scheduler: "+operation, err)
}
