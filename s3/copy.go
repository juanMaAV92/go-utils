package s3

import (
	"context"
	"errors"
	"net/url"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/juanMaAV92/go-utils/internal/awsclient"
	semconv "go.opentelemetry.io/otel/semconv/v1.34.0"
)

// CopyObjectRequest says what to copy, and where.
type CopyObjectRequest struct {
	SourceBucket      string
	SourceKey         string
	DestinationBucket string // empty is SourceBucket
	DestinationKey    string

	// FailIfExists returns ErrObjectAlreadyExists instead of replacing the destination.
	FailIfExists bool
	// Replace has the metadata of the copy: all of it, also what is empty. If it is nil
	// the copy keeps that of the source.
	Replace *ObjectMetadata
}

// ObjectMetadata goes with an object.
type ObjectMetadata struct {
	ContentType  string
	CacheControl string
	Metadata     map[string]string
}

// CopyObjectResponse says how the copy was stored.
type CopyObjectResponse struct {
	ETag      string
	VersionId string // only if the bucket keeps versions
}

// CopyObject copies an object within S3, without downloading it. The source may have up
// to 5 GB.
func (s *Storage) CopyObject(ctx context.Context, req CopyObjectRequest) (*CopyObjectResponse, error) {
	if req.DestinationBucket == "" {
		req.DestinationBucket = req.SourceBucket
	}
	var out *CopyObjectResponse
	err := s.do(ctx, "copy_object", req.DestinationBucket, req.DestinationKey, func(ctx context.Context, call *awsclient.Call) error {
		call.Add(semconv.AWSS3CopySource(req.SourceBucket + "/" + req.SourceKey))
		if req.SourceBucket == "" || req.SourceKey == "" {
			return errors.New("s3: the source bucket and key are required")
		}
		in := &awss3.CopyObjectInput{
			Bucket: &req.DestinationBucket, Key: &req.DestinationKey, CopySource: aws.String(copySource(req.SourceBucket, req.SourceKey)),
		}
		if req.FailIfExists {
			in.IfNoneMatch = aws.String("*")
		}
		if m := req.Replace; m != nil {
			in.MetadataDirective = types.MetadataDirectiveReplace
			in.ContentType, in.CacheControl, in.Metadata = optional(m.ContentType), optional(m.CacheControl), m.Metadata
		}
		o, err := s.client.CopyObject(ctx, in)
		if err != nil {
			return translate("copy object", err)
		}
		out = &CopyObjectResponse{VersionId: aws.ToString(o.VersionId)}
		if o.CopyObjectResult != nil {
			out.ETag = aws.ToString(o.CopyObjectResult.ETag)
		}
		return nil
	})
	return out, err
}

// copySource escapes the key, which goes in a header that S3 reads as part of a URL. It
// reads a plus sign as a space.
func copySource(bucket, key string) string {
	parts := strings.Split(key, "/")
	for i, part := range parts {
		parts[i] = strings.ReplaceAll(url.PathEscape(part), "+", "%2B")
	}
	return bucket + "/" + strings.Join(parts, "/")
}
