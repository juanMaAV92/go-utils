package s3_test

import (
	"context"
	"errors"
	"io"
	"log"
	"strings"

	"github.com/juanMaAV92/go-utils/logger"
	"github.com/juanMaAV92/go-utils/s3"
)

func Example() {
	ctx := context.Background()
	cfg, err := s3.ConfigFromEnv("S3")
	if err != nil {
		log.Fatal(err)
	}
	storage, err := s3.New(ctx, cfg, logger.New("docs", "production"))
	if err != nil {
		log.Fatal(err)
	}
	if _, err := storage.PutObject(ctx, s3.PutObjectRequest{Bucket: "docs", Key: "a.txt", Body: strings.NewReader("hi")}); err != nil {
		log.Fatal(err)
	}
	obj, err := storage.GetObject(ctx, s3.GetObjectRequest{Bucket: "docs", Key: "a.txt"})
	if errors.Is(err, s3.ErrObjectNotFound) {
		return
	}
	if err != nil {
		log.Fatal(err)
	}
	defer obj.Body.Close() //nolint:errcheck // it was only read
	_, _ = io.Copy(io.Discard, obj.Body)
}

func ExampleStorage_PresignPutObject() {
	var storage *s3.Storage
	u, err := storage.PresignPutObject(context.Background(), s3.PresignPutRequest{Bucket: "docs", Key: "a.pdf", ContentType: "application/pdf"})
	if err != nil {
		log.Fatal(err)
	}
	_, _, _ = u.URL, u.Headers, u.ExpiresAt // whoever uploads needs the three
}
