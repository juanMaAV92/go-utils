package s3

import (
	"errors"

	"github.com/juanMaAV92/go-utils/internal/awsclient"
)

// Errors of an operation, for errors.Is. They are not logged as failures.
var (
	// ErrObjectNotFound means that the key does not exist. Without permission to list the
	// bucket, S3 answers that the access is denied instead. HeadObject also returns it if
	// the bucket does not exist, because S3 does not tell them apart.
	ErrObjectNotFound = errors.New("s3: object not found")
	// ErrObjectAlreadyExists is for a copy with FailIfExists.
	ErrObjectAlreadyExists = errors.New("s3: the object already exists")
)

func translate(operation string, err error) error {
	switch awsclient.Code(err) {
	case "NoSuchKey", "NotFound":
		return ErrObjectNotFound
	case "PreconditionFailed", "ConditionalRequestConflict":
		return ErrObjectAlreadyExists
	}
	return awsclient.Error("s3: "+operation, err)
}
