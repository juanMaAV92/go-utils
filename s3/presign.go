package s3

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/juanMaAV92/go-utils/internal/awsclient"
)

// Limits of a signed URL.
const (
	DefaultPresignExpiration = 5 * time.Minute
	MaxPresignExpiration     = 7 * 24 * time.Hour
)

// PresignPutRequest says what may be uploaded.
type PresignPutRequest struct {
	Bucket      string
	Key         string
	ContentType string            // optional
	Metadata    map[string]string // optional
	ExpiresIn   time.Duration     // 0 is DefaultPresignExpiration
}

// PresignGetRequest says what may be downloaded.
type PresignGetRequest struct {
	Bucket    string
	Key       string
	ExpiresIn time.Duration // 0 is DefaultPresignExpiration
}

// PresignedURL gives access to one object to whoever has it. Printing it leaves out the
// signature.
type PresignedURL struct {
	URL string
	// ExpiresAt is when it stops working: after ExpiresIn, or before if the credentials
	// that signed it expire first, as those of a role do.
	ExpiresAt time.Time
	// Headers have to be sent as they are, or S3 rejects the request.
	Headers http.Header
}

// String leaves the signature out.
func (u PresignedURL) String() string {
	address, _, _ := strings.Cut(u.URL, "?")
	return fmt.Sprintf("%s (signed, until %s)", address, u.ExpiresAt.Format(time.RFC3339))
}

// GoString leaves the signature out.
func (u PresignedURL) GoString() string { return u.String() }

// PresignPutObject signs a URL to upload an object with a PUT.
func (s *Storage) PresignPutObject(ctx context.Context, req PresignPutRequest) (*PresignedURL, error) {
	return s.presign(ctx, "presign_put", req.Bucket, req.Key, req.ExpiresIn,
		func(ctx context.Context, expires func(*awss3.PresignOptions)) (*v4.PresignedHTTPRequest, error) {
			return s.presigner.PresignPutObject(ctx, &awss3.PutObjectInput{
				Bucket: &req.Bucket, Key: &req.Key, ContentType: optional(req.ContentType), Metadata: req.Metadata,
			}, expires)
		})
}

// PresignGetObject signs a URL to download an object with a GET. It does not check that
// the object exists.
func (s *Storage) PresignGetObject(ctx context.Context, req PresignGetRequest) (*PresignedURL, error) {
	return s.presign(ctx, "presign_get", req.Bucket, req.Key, req.ExpiresIn,
		func(ctx context.Context, expires func(*awss3.PresignOptions)) (*v4.PresignedHTTPRequest, error) {
			return s.presigner.PresignGetObject(ctx, &awss3.GetObjectInput{Bucket: &req.Bucket, Key: &req.Key}, expires)
		})
}

func (s *Storage) presign(ctx context.Context, step, bucket, key string, expiresIn time.Duration,
	sign func(ctx context.Context, expires func(*awss3.PresignOptions)) (*v4.PresignedHTTPRequest, error),
) (*PresignedURL, error) {
	var out *PresignedURL
	err := s.do(ctx, step, bucket, key, func(ctx context.Context, _ *awsclient.Call) error {
		if expiresIn == 0 {
			expiresIn = DefaultPresignExpiration
		}
		if expiresIn < time.Second || expiresIn > MaxPresignExpiration {
			return fmt.Errorf("s3: a URL cannot last for %s: from 1s to %s", expiresIn, MaxPresignExpiration)
		}
		until := time.Now().Add(expiresIn)
		credentials, err := s.client.Options().Credentials.Retrieve(ctx)
		if err != nil {
			return awsclient.Error("s3: credentials", err)
		}
		if credentials.CanExpire && credentials.Expires.Before(until) {
			until = credentials.Expires
		}
		signed, err := sign(ctx, awss3.WithPresignExpires(expiresIn))
		if err != nil {
			return awsclient.Error("s3: presign", err)
		}
		headers := signed.SignedHeader.Clone()
		headers.Del("Host")
		out = &PresignedURL{URL: signed.URL, ExpiresAt: until, Headers: headers}
		return nil
	})
	return out, err
}
