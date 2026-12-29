// Package objectstore keeps provider-specific APIs out of Rock's storage consumers.
package objectstore

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// Store only exposes immutable writes and reads. No listing or bucket administration.
type Store interface {
	Create(context.Context, string, io.ReadSeeker) error
	Open(context.Context, string) (io.ReadCloser, error)
}

type S3 struct {
	client *s3.Client
	bucket string
}

var bucketName = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{1,61}[a-z0-9]$`)

func Load() (Store, error) {
	s, err := load("ROCK_S3_")
	if s == nil {
		return nil, err
	}
	return s, nil
}

func load(prefix string) (*S3, error) {
	endpoint, bucket := os.Getenv(prefix+"ENDPOINT"), os.Getenv(prefix+"BUCKET")
	region := os.Getenv(prefix + "REGION")
	key, secret := os.Getenv(prefix+"ACCESS_KEY"), os.Getenv(prefix+"SECRET_KEY")
	if endpoint == "" && bucket == "" && region == "" && key == "" && secret == "" {
		return nil, nil
	}
	u, err := url.Parse(endpoint)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil ||
		u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || !bucketName.MatchString(bucket) ||
		strings.Contains(bucket, "..") || key == "" || secret == "" || region == "" {
		return nil, errors.New("invalid Rock S3 configuration: check endpoint, bucket, region and credentials")
	}
	// Never use ambient cloud credentials or redirect a signed request to another host.
	client := s3.New(s3.Options{
		BaseEndpoint: aws.String(endpoint), Region: region, UsePathStyle: true,
		Credentials: credentials.NewStaticCredentialsProvider(key, secret, ""),
		HTTPClient: &http.Client{Timeout: 2 * time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		}},
		DisableLogOutputChecksumValidationSkipped: true,
	})
	return &S3{client: client, bucket: bucket}, nil
}

func (s *S3) Create(ctx context.Context, key string, src io.ReadSeeker) error {
	_, err := s.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket: &s.bucket, Key: &key, Body: src, IfNoneMatch: aws.String("*"),
	})
	return err
}

func (s *S3) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	out, err := s.client.GetObject(ctx, &s3.GetObjectInput{Bucket: &s.bucket, Key: &key})
	if err != nil {
		return nil, err
	}
	return out.Body, nil
}
