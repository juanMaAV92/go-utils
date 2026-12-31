package s3

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awss3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/juanMaAV92/go-utils/internal/awstest"
	"github.com/juanMaAV92/go-utils/internal/logtest"
	"github.com/juanMaAV92/go-utils/logger"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestMain(m *testing.M) { awstest.Main(m) }

func open(t *testing.T) (*Storage, string, *logtest.Recorder) {
	t.Helper()
	log := &logtest.Recorder{}
	s, err := New(t.Context(), Config{Region: "us-east-1", Endpoint: awstest.Endpoint(t)}, log)
	if err != nil {
		t.Fatal(err)
	}
	bucket := awstest.Name(t)
	if _, err := s.Client().CreateBucket(t.Context(), &awss3.CreateBucketInput{Bucket: &bucket}); err != nil {
		t.Fatal(err)
	}
	return s, bucket, log
}

func put(t *testing.T, s *Storage, bucket, key, body string, change ...func(*PutObjectRequest)) {
	t.Helper()
	req := PutObjectRequest{Bucket: bucket, Key: key, Body: strings.NewReader(body)}
	for _, fn := range change {
		fn(&req)
	}
	if _, err := s.PutObject(t.Context(), req); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, s *Storage, bucket, key string) (string, *GetObjectResponse) {
	t.Helper()
	out, err := s.GetObject(t.Context(), GetObjectRequest{Bucket: bucket, Key: key})
	if err != nil {
		t.Fatalf("%s: %v", key, err)
	}
	defer func() { _ = out.Body.Close() }()
	body, err := io.ReadAll(out.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(body), out
}

func TestConfigFromEnv(t *testing.T) {
	if _, err := ConfigFromEnv("MEDIA_S3"); err == nil || !strings.Contains(err.Error(), "MEDIA_S3_REGION") {
		t.Errorf("got %v", err)
	}
	t.Setenv("MEDIA_S3_REGION", "us-east-1")
	t.Setenv("MEDIA_S3_ENDPOINT", "http://x")
	if cfg, err := ConfigFromEnv("MEDIA_S3"); err != nil || cfg != (Config{"us-east-1", "http://x"}) {
		t.Errorf("got %+v, %v", cfg, err)
	}
	if _, err := New(t.Context(), Config{}, nil); err == nil {
		t.Error("the region is required")
	}
}

func TestObject_RoundTrip(t *testing.T) {
	s, bucket, _ := open(t)
	put(t, s, bucket, "a.txt", "hello", func(r *PutObjectRequest) {
		r.ContentType, r.Metadata = "text/plain", map[string]string{"owner": "ana"}
	})
	body, got := read(t, s, bucket, "a.txt")
	if body != "hello" || got.ContentType != "text/plain" || got.ContentLength != 5 || got.ETag == "" || got.Metadata["owner"] != "ana" || got.LastModified.IsZero() {
		t.Errorf("got %q, %+v", body, got)
	}
	info, err := s.HeadObject(t.Context(), bucket, "a.txt")
	if err != nil || info.ContentType != "text/plain" || info.ContentLength != 5 || info.ETag != got.ETag || info.Metadata["owner"] != "ana" || info.LastModified.IsZero() {
		t.Errorf("got %+v, %v", info, err)
	}
	for range 2 { // deleting what is not there is not an error
		if err := s.DeleteObject(t.Context(), bucket, "a.txt"); err != nil {
			t.Error(err)
		}
	}
}

func TestNotFound(t *testing.T) {
	s, bucket, log := open(t)
	operations := func(bucket string) map[string]error {
		_, get := s.GetObject(t.Context(), GetObjectRequest{Bucket: bucket, Key: "no"})
		_, head := s.HeadObject(t.Context(), bucket, "no")
		_, copied := s.CopyObject(t.Context(), CopyObjectRequest{SourceBucket: bucket, SourceKey: "no", DestinationKey: "x"})
		return map[string]error{"get": get, "head": head, "copy": copied}
	}
	for name, err := range operations(bucket) {
		if !errors.Is(err, ErrObjectNotFound) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	if len(log.Entries()) != 0 {
		t.Errorf("it is not a failure: %s", log.Text())
	}
	for name, err := range operations(awstest.Name(t)) {
		// A HEAD has no body, so S3 cannot say which of the two is missing.
		if err == nil || errors.Is(err, ErrObjectNotFound) != (name == "head") {
			t.Errorf("%s without the bucket: got %v", name, err)
		}
	}
}

func TestRejects(t *testing.T) {
	s, _, _ := open(t)
	ctx := t.Context()
	for name, err := range map[string]error{
		"get":     second(s.GetObject(ctx, GetObjectRequest{Key: "k"})),
		"head":    second(s.HeadObject(ctx, "b", "")),
		"delete":  s.DeleteObject(ctx, "", "k"),
		"put":     second(s.PutObject(ctx, PutObjectRequest{Bucket: "b", Key: "k"})),
		"copy":    second(s.CopyObject(ctx, CopyObjectRequest{SourceBucket: "b", SourceKey: "k"})),
		"presign": second(s.PresignGetObject(ctx, PresignGetRequest{Bucket: "b"})),
	} {
		if err == nil || !strings.Contains(err.Error(), "required") {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func second[T any](_ T, err error) error { return err }

func TestCopy_Keys(t *testing.T) {
	s, bucket, _ := open(t)
	for _, key := range []string{"plain", "a b/ñ+1%.txt", "a//b", "?x=1#y", "a%20b", "/start", "x&y=z;'\"(1)"} {
		put(t, s, bucket, key, "body of "+key)
		out, err := s.CopyObject(t.Context(), CopyObjectRequest{SourceBucket: bucket, SourceKey: key, DestinationKey: "copy of " + key})
		if err != nil {
			t.Errorf("%q: %v", key, err)
			continue
		}
		if body, got := read(t, s, bucket, "copy of "+key); body != "body of "+key || out.ETag != got.ETag {
			t.Errorf("%q: got %q", key, body)
		}
	}
}

func TestCopy_OtherBucket(t *testing.T) {
	s, from, _ := open(t)
	_, to, _ := open(t)
	put(t, s, from, "k", "v")
	if _, err := s.CopyObject(t.Context(), CopyObjectRequest{SourceBucket: from, SourceKey: "k", DestinationBucket: to, DestinationKey: "k2"}); err != nil {
		t.Fatal(err)
	}
	if body, _ := read(t, s, to, "k2"); body != "v" {
		t.Errorf("got %q", body)
	}
}

func TestCopy_Metadata(t *testing.T) {
	s, bucket, _ := open(t)
	put(t, s, bucket, "k", "v", func(r *PutObjectRequest) {
		r.ContentType, r.Metadata = "text/plain", map[string]string{"owner": "ana"}
	})
	for name, replace := range map[string]*ObjectMetadata{
		"kept":     nil,
		"replaced": {ContentType: "text/csv", CacheControl: "no-store", Metadata: map[string]string{"by": "leo"}},
	} {
		if _, err := s.CopyObject(t.Context(), CopyObjectRequest{SourceBucket: bucket, SourceKey: "k", DestinationKey: name, Replace: replace}); err != nil {
			t.Fatal(err)
		}
	}
	if _, got := read(t, s, bucket, "kept"); got.ContentType != "text/plain" || got.Metadata["owner"] != "ana" {
		t.Errorf("got %+v", got)
	}
	head, err := s.Client().HeadObject(t.Context(), &awss3.HeadObjectInput{Bucket: &bucket, Key: aws.String("replaced")})
	if err != nil {
		t.Fatal(err)
	}
	if aws.ToString(head.ContentType) != "text/csv" || aws.ToString(head.CacheControl) != "no-store" || head.Metadata["by"] != "leo" || head.Metadata["owner"] != "" {
		t.Errorf("got %+v", head)
	}
}

func TestCopy_FailIfExists(t *testing.T) {
	s, bucket, log := open(t)
	put(t, s, bucket, "from", "new")
	put(t, s, bucket, "taken", "old")
	req := CopyObjectRequest{SourceBucket: bucket, SourceKey: "from", DestinationKey: "taken", FailIfExists: true}
	if _, err := s.CopyObject(t.Context(), req); !errors.Is(err, ErrObjectAlreadyExists) {
		t.Errorf("got %v", err)
	}
	if body, _ := read(t, s, bucket, "taken"); body != "old" {
		t.Errorf("it was overwritten: %q", body)
	}
	if len(log.Entries(logger.ErrorLevel)) != 0 {
		t.Errorf("it is not a failure: %s", log.Text())
	}
	req.DestinationKey = "free"
	if _, err := s.CopyObject(t.Context(), req); err != nil {
		t.Error(err)
	}
	req.DestinationKey, req.FailIfExists = "taken", false
	if _, err := s.CopyObject(t.Context(), req); err != nil {
		t.Error(err)
	}
	if body, _ := read(t, s, bucket, "taken"); body != "new" {
		t.Errorf("got %q", body)
	}
}

// Someone else writes the same key at the same time.
func TestCopy_Conflict(t *testing.T) {
	var condition string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		condition = r.Header.Get("If-None-Match")
		w.WriteHeader(http.StatusConflict)
		_, _ = io.WriteString(w, `<Error><Code>ConditionalRequestConflict</Code><Message>m</Message></Error>`)
	}))
	defer srv.Close()
	s, err := New(t.Context(), Config{Region: "us-east-1", Endpoint: srv.URL}, nil, WithClientOptions(func(o *awss3.Options) { o.RetryMaxAttempts = 1 }))
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.CopyObject(t.Context(), CopyObjectRequest{SourceBucket: "bucket", SourceKey: "a", DestinationKey: "b", FailIfExists: true})
	if !errors.Is(err, ErrObjectAlreadyExists) || condition != "*" {
		t.Errorf("got %v with %q", err, condition)
	}
}

func TestPresign_UseIt(t *testing.T) {
	s, bucket, _ := open(t)
	up, err := s.PresignPutObject(t.Context(), PresignPutRequest{Bucket: bucket, Key: "a b.txt", ContentType: "text/plain", Metadata: map[string]string{"owner": "ana"}})
	if err != nil {
		t.Fatal(err)
	}
	if up.Headers.Get("Content-Type") != "text/plain" || up.Headers.Get("X-Amz-Meta-Owner") != "ana" || len(up.Headers) != 2 {
		t.Errorf("got %v", up.Headers)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPut, up.URL, strings.NewReader("hello"))
	if err != nil {
		t.Fatal(err)
	}
	req.Header = up.Headers
	if res := send(t, req); res != "" {
		t.Errorf("got %q", res)
	}
	if body, got := read(t, s, bucket, "a b.txt"); body != "hello" || got.ContentType != "text/plain" || got.Metadata["owner"] != "ana" {
		t.Errorf("got %q, %+v", body, got)
	}
	down, err := s.PresignGetObject(t.Context(), PresignGetRequest{Bucket: bucket, Key: "a b.txt"})
	if err != nil || len(down.Headers) != 0 {
		t.Fatalf("got %v, %v", down, err)
	}
	req, _ = http.NewRequestWithContext(t.Context(), http.MethodGet, down.URL, nil)
	if res := send(t, req); res != "hello" {
		t.Errorf("got %q", res)
	}
}

func send(t *testing.T, req *http.Request) string {
	t.Helper()
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	body, _ := io.ReadAll(res.Body)
	if res.StatusCode != http.StatusOK {
		t.Errorf("got %d: %s", res.StatusCode, body)
	}
	return string(body)
}

// offline is enough to sign.
func offline(t *testing.T, log logger.Logger, credentials aws.CredentialsProvider) *Storage {
	t.Helper()
	s, err := New(t.Context(), Config{Region: "us-east-1"}, log, WithClientOptions(func(o *awss3.Options) {
		if credentials != nil {
			o.Credentials = credentials
		}
	}))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestPresign_Expiration(t *testing.T) {
	forever := offline(t, nil, nil)
	brief := offline(t, nil, aws.CredentialsProviderFunc(func(context.Context) (aws.Credentials, error) {
		return aws.Credentials{AccessKeyID: "a", SecretAccessKey: "b", CanExpire: true, Expires: time.Now().Add(10 * time.Minute)}, nil
	}))
	for name, tc := range map[string]struct {
		s        *Storage
		in, want time.Duration // want 0 is an error
	}{
		"default":            {forever, 0, DefaultPresignExpiration},
		"given":              {forever, time.Hour, time.Hour},
		"max":                {forever, MaxPresignExpiration, MaxPresignExpiration},
		"too long":           {forever, 8 * 24 * time.Hour, 0},
		"less than a second": {forever, time.Millisecond, 0},
		"negative":           {forever, -time.Second, 0},
		"credentials first":  {brief, time.Hour, 10 * time.Minute},
		"credentials after":  {brief, time.Minute, time.Minute},
	} {
		get, err1 := tc.s.PresignGetObject(t.Context(), PresignGetRequest{Bucket: "bucket", Key: "k", ExpiresIn: tc.in})
		put, err2 := tc.s.PresignPutObject(t.Context(), PresignPutRequest{Bucket: "bucket", Key: "k", ExpiresIn: tc.in})
		if tc.want == 0 {
			if err1 == nil || err2 == nil {
				t.Errorf("%s: it was accepted", name)
			}
			continue
		}
		if err1 != nil || err2 != nil {
			t.Errorf("%s: %v, %v", name, err1, err2)
			continue
		}
		for _, u := range []*PresignedURL{get, put} {
			if left := time.Until(u.ExpiresAt); left > tc.want || left < tc.want-30*time.Second {
				t.Errorf("%s: it expires in %s", name, left)
			}
		}
	}
}

func record(t *testing.T) *tracetest.InMemoryExporter {
	t.Helper()
	spans := tracetest.NewInMemoryExporter()
	before := otel.GetTracerProvider()
	otel.SetTracerProvider(sdktrace.NewTracerProvider(sdktrace.WithSyncer(spans)))
	t.Cleanup(func() { otel.SetTracerProvider(before) })
	return spans
}

func TestPresign_NotLogged(t *testing.T) {
	spans := record(t)
	log := &logtest.Recorder{}
	u, err := offline(t, log, nil).PresignGetObject(t.Context(), PresignGetRequest{Bucket: "bucket", Key: "k"})
	if err != nil {
		t.Fatal(err)
	}
	signature := u.URL[strings.Index(u.URL, "X-Amz-Signature=")+len("X-Amz-Signature="):][:20]
	var text bytes.Buffer
	fmt.Fprintf(&text, "%s %+v %v %v %+v %#v %s", log.Text(), spans.GetSpans(), u, *u, *u, *u, u)
	if strings.Contains(text.String(), signature) || !strings.Contains(u.String(), "/k") {
		t.Errorf("got %s", text.String())
	}
}

func TestSpans(t *testing.T) {
	spans := record(t)
	s, bucket, _ := open(t)
	put(t, s, bucket, "k", "v")
	_, _ = s.GetObject(t.Context(), GetObjectRequest{Bucket: bucket, Key: "no"})
	got := spans.GetSpans()
	if len(got) != 2 || got[0].Name != "s3.put_object" || got[1].Name != "s3.get_object" {
		t.Fatalf("got %+v", got)
	}
	attrs := map[string]string{}
	for _, a := range got[0].Attributes {
		attrs[string(a.Key)] = a.Value.String()
	}
	if attrs["aws.s3.bucket"] != bucket || attrs["aws.s3.key"] != "k" || got[0].Status.Code != codes.Unset || got[1].Status.Code != codes.Error {
		t.Errorf("got %+v", got)
	}
}
