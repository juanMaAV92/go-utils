// Package s3 stores objects in Amazon S3, copies them and signs URLs for others to
// upload and download them.
package s3

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/juanMaAV92/go-utils/internal/awsclient"
	"github.com/juanMaAV92/go-utils/logger"
	"go.opentelemetry.io/otel"
	semconv "go.opentelemetry.io/otel/semconv/v1.34.0"
	"go.opentelemetry.io/otel/trace"
)

// Storage is a client of S3. It is safe for concurrent use.
type Storage struct {
	client    *awss3.Client
	presigner *awss3.PresignClient
	calls     awsclient.Client
}

type options struct{ client []func(*awss3.Options) }

// Option configures New.
type Option func(*options)

// WithClientOptions changes what Config does not cover. It runs last.
func WithClientOptions(fn func(*awss3.Options)) Option {
	return func(o *options) { o.client = append(o.client, fn) }
}

// New creates a Storage with the credentials of the environment. It does not connect.
// log is optional.
func New(ctx context.Context, cfg Config, log logger.Logger, opts ...Option) (*Storage, error) {
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	awsCfg, err := awsclient.Load(ctx, cfg.Region)
	if err != nil {
		return nil, err
	}
	client := awss3.NewFromConfig(awsCfg, append([]func(*awss3.Options){func(c *awss3.Options) {
		if cfg.Endpoint != "" {
			c.BaseEndpoint = &cfg.Endpoint
			c.UsePathStyle = true // a local one has no subdomain for each bucket
		}
	}}, o.client...)...)
	return &Storage{client, awss3.NewPresignClient(client), awsclient.Client{
		Log: log, Tracer: otel.Tracer("github.com/juanMaAV92/go-utils/s3"),
		Expected: []error{ErrObjectNotFound, ErrObjectAlreadyExists},
	}}, nil
}

// Client gives direct access to the SDK, for what this package does not cover.
func (s *Storage) Client() *awss3.Client { return s.client }

func (s *Storage) do(ctx context.Context, step, bucket, key string, fn func(ctx context.Context, call *awsclient.Call) error) error {
	call := awsclient.Call{Step: "s3." + step, Kind: trace.SpanKindClient}
	call.Add(semconv.AWSS3Bucket(bucket), semconv.AWSS3Key(key))
	return s.calls.Do(ctx, call, func(ctx context.Context, call *awsclient.Call) error {
		if bucket == "" || key == "" {
			return errors.New("s3: bucket and key are required")
		}
		return fn(ctx, call)
	})
}

// GetObjectRequest says what to download.
type GetObjectRequest struct {
	Bucket string
	Key    string
}

// GetObjectResponse is an object. Its Body has to be closed.
type GetObjectResponse struct {
	Body          io.ReadCloser
	ContentType   string
	ContentLength int64
	ETag          string
	LastModified  time.Time
	Metadata      map[string]string
}

// GetObject downloads an object. ctx has to live until the Body is read.
func (s *Storage) GetObject(ctx context.Context, req GetObjectRequest) (*GetObjectResponse, error) {
	var out *GetObjectResponse
	err := s.do(ctx, "get_object", req.Bucket, req.Key, func(ctx context.Context, _ *awsclient.Call) error {
		o, err := s.client.GetObject(ctx, &awss3.GetObjectInput{Bucket: &req.Bucket, Key: &req.Key})
		if err != nil {
			return translate("get object", err)
		}
		out = &GetObjectResponse{
			Body: o.Body, ContentType: aws.ToString(o.ContentType), ContentLength: aws.ToInt64(o.ContentLength),
			ETag: aws.ToString(o.ETag), LastModified: aws.ToTime(o.LastModified), Metadata: o.Metadata,
		}
		return nil
	})
	return out, err
}

// PutObjectRequest is what to upload.
type PutObjectRequest struct {
	Bucket string
	Key    string
	// Body has to be seekable, because it is read once to sign it and again on each
	// attempt: an *os.File, a *bytes.Reader or a *strings.Reader.
	Body        io.ReadSeeker
	ContentType string            // optional
	Metadata    map[string]string // optional
}

// PutObjectResult says how it was stored.
type PutObjectResult struct {
	VersionId string // only if the bucket keeps versions
}

// PutObject uploads an object, or replaces it.
func (s *Storage) PutObject(ctx context.Context, req PutObjectRequest) (*PutObjectResult, error) {
	var out *PutObjectResult
	err := s.do(ctx, "put_object", req.Bucket, req.Key, func(ctx context.Context, _ *awsclient.Call) error {
		if req.Body == nil {
			return errors.New("s3: body is required")
		}
		o, err := s.client.PutObject(ctx, &awss3.PutObjectInput{
			Bucket: &req.Bucket, Key: &req.Key, Body: req.Body, ContentType: optional(req.ContentType), Metadata: req.Metadata,
		})
		if err != nil {
			return translate("put object", err)
		}
		out = &PutObjectResult{VersionId: aws.ToString(o.VersionId)}
		return nil
	})
	return out, err
}

// DeleteObject removes an object. It is not an error if it does not exist.
func (s *Storage) DeleteObject(ctx context.Context, bucket, key string) error {
	return s.do(ctx, "delete_object", bucket, key, func(ctx context.Context, _ *awsclient.Call) error {
		if _, err := s.client.DeleteObject(ctx, &awss3.DeleteObjectInput{Bucket: &bucket, Key: &key}); err != nil {
			return translate("delete object", err)
		}
		return nil
	})
}

// ObjectInfo is what is known of an object without downloading it.
type ObjectInfo struct {
	ContentType   string
	ContentLength int64
	ETag          string
	LastModified  time.Time
	Metadata      map[string]string
}

// HeadObject reads the metadata of an object, or returns ErrObjectNotFound.
func (s *Storage) HeadObject(ctx context.Context, bucket, key string) (*ObjectInfo, error) {
	var out *ObjectInfo
	err := s.do(ctx, "head_object", bucket, key, func(ctx context.Context, _ *awsclient.Call) error {
		o, err := s.client.HeadObject(ctx, &awss3.HeadObjectInput{Bucket: &bucket, Key: &key})
		if err != nil {
			return translate("head object", err)
		}
		out = &ObjectInfo{
			ContentType: aws.ToString(o.ContentType), ContentLength: aws.ToInt64(o.ContentLength),
			ETag: aws.ToString(o.ETag), LastModified: aws.ToTime(o.LastModified), Metadata: o.Metadata,
		}
		return nil
	})
	return out, err
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
