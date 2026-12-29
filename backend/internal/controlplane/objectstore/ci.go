package objectstore

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// Transfers are disposable, unlike source snapshots. Never share their bucket.
type Transfers struct{ store *S3 }

func LoadTransfers() (*Transfers, error) {
	s, err := load("ROCK_CI_S3_")
	if s == nil {
		return nil, err
	}
	if s.bucket == os.Getenv("ROCK_S3_BUCKET") || os.Getenv("ROCK_CI_S3_ACCESS_KEY") == os.Getenv("ROCK_S3_ACCESS_KEY") {
		return nil, errors.New("CI requires a separate S3 bucket and account")
	}
	return &Transfers{s}, nil
}

func (t *Transfers) Bucket() string {
	if t == nil {
		return ""
	}
	return t.store.bucket
}

// A lost Kubernetes response must reproduce exactly the same immutable Secret.
type workflowSigner struct{ created time.Time }

func (s workflowSigner) PresignHTTP(ctx context.Context, creds aws.Credentials, req *http.Request, hash, service, region string, _ time.Time, opts ...func(*v4.SignerOptions)) (string, http.Header, error) {
	return v4.NewSigner().PresignHTTP(ctx, creds, req, hash, service, region, s.created, opts...)
}

func (t *Transfers) Stage(ctx context.Context, key string, src []byte, created time.Time) (string, error) {
	const ttl = 20 * time.Minute
	if created.IsZero() || time.Since(created) >= ttl || len(src) == 0 {
		return "", errors.New("invalid CI transfer")
	}
	s := t.store
	if err := s.Create(ctx, key, bytes.NewReader(src)); err != nil {
		var denied interface{ HTTPStatusCode() int }
		if !errors.As(err, &denied) || denied.HTTPStatusCode() != http.StatusPreconditionFailed {
			return "", err
		}
		body, err := s.Open(ctx, key)
		if err != nil {
			return "", err
		}
		defer body.Close()
		buf := make([]byte, 32<<10)
		defer clear(buf)
		for remaining := src; len(remaining) > 0; {
			n := min(len(remaining), len(buf))
			if _, err := io.ReadFull(body, buf[:n]); err != nil || !bytes.Equal(remaining[:n], buf[:n]) {
				return "", errors.New("conflicting CI context")
			}
			remaining = remaining[n:]
		}
		if n, err := body.Read(buf); n != 0 || err != io.EOF {
			return "", errors.New("conflicting CI context")
		}
	}
	client := s3.NewPresignClient(s.client, func(o *s3.PresignOptions) {
		o.Expires, o.Presigner = ttl, workflowSigner{created}
	})
	get, err := client.PresignGetObject(ctx, &s3.GetObjectInput{Bucket: &s.bucket, Key: &key})
	if err != nil {
		return "", err
	}
	return get.URL, nil
}

func (t *Transfers) Remove(ctx context.Context, key string) error {
	_, err := t.store.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &t.store.bucket, Key: &key})
	return err
}
