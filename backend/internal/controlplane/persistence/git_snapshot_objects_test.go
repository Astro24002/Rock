package persistence

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/objectstore"
	"rock/internal/controlplane/repobrowse"
)

type testObjects struct {
	files        map[string][]byte
	failManifest bool
}

func (s *testObjects) Create(_ context.Context, key string, src io.ReadSeeker) error {
	if s.failManifest && strings.HasSuffix(key, "manifest.json") {
		return errors.New("private storage error")
	}
	data, err := io.ReadAll(src)
	s.files[key] = data
	return err
}

func (s *testObjects) Open(_ context.Context, key string) (io.ReadCloser, error) {
	data, ok := s.files[key]
	if !ok {
		return nil, os.ErrNotExist
	}
	return io.NopCloser(bytes.NewReader(data)), nil
}

func TestGitSnapshotObjectFailures(t *testing.T) {
	r, p, user := snapshotFixture(t)
	ctx := t.Context()
	store := &testObjects{files: map[string][]byte{}, failManifest: true}
	r.SnapshotObjects = store
	export := func(w io.Writer) (repobrowse.SourceTree, error) { return snapshotExport(w, "Dockerfile") }
	_, err := r.EnsureGitSnapshot(ctx, p, "main", snapshotCommit, "", user, export)
	require.ErrorIs(t, err, repobrowse.ErrUnavailable)
	list, err := r.GitSnapshots(ctx, p)
	require.NoError(t, err)
	require.Empty(t, list)
	store.failManifest = false
	meta, err := r.EnsureGitSnapshot(ctx, p, "main", snapshotCommit, "", user, export)
	require.NoError(t, err)
	prefix := "sources/v1/" + p.TeamID.String() + "/" + p.ID.String() + "/" + meta.ID.String() + "/"
	for _, name := range []string{"manifest.json", "source.tar"} {
		key := prefix + name
		original := store.files[key]
		require.NotEmpty(t, original)
		store.files[key] = []byte("corrupt")
		_, _, err = r.OpenGitSnapshot(ctx, p, meta.ID)
		require.ErrorIs(t, err, repobrowse.ErrUnavailable)
		delete(store.files, key)
		_, err = r.EnsureGitSnapshot(ctx, p, "main", snapshotCommit, "", user, nil)
		require.ErrorIs(t, err, repobrowse.ErrUnavailable)
		store.files[key] = original
	}
	files, err := os.ReadDir(os.Getenv("ROCK_SOURCE_ROOT"))
	require.NoError(t, err)
	require.Empty(t, files)
}

// Run against a disposable server, never a configured cluster or developer bucket.
func TestGitSnapshotMinIO(t *testing.T) {
	binary := os.Getenv("ROCK_TEST_MINIO_BINARY")
	if binary == "" {
		t.Skip("set ROCK_TEST_MINIO_BINARY to a local MinIO executable")
	}
	r, p, user := snapshotFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	addr := listener.Addr().String()
	require.NoError(t, listener.Close())
	endpoint, bucket := "http://"+addr, "rock-test"
	key, secret := uuid.NewString()[:16], uuid.NewString()
	data := t.TempDir()
	start := func() func() {
		cmd := exec.CommandContext(ctx, binary, "server", "--address", addr, data)
		cmd.Env = []string{"HOME=" + t.TempDir(), "MINIO_BROWSER=off", "MINIO_ROOT_USER=" + key, "MINIO_ROOT_PASSWORD=" + secret}
		require.NoError(t, cmd.Start())
		return func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }
	}
	stop := start()
	defer func() { stop() }()
	admin := s3.New(s3.Options{BaseEndpoint: &endpoint, Region: "us-east-1", UsePathStyle: true,
		Credentials: credentials.NewStaticCredentialsProvider(key, secret, ""), RetryMaxAttempts: 1})
	wait := func() {
		require.Eventually(t, func() bool {
			_, err := admin.ListBuckets(ctx, &s3.ListBucketsInput{})
			return err == nil
		}, 15*time.Second, 200*time.Millisecond)
	}
	wait()
	_, err = admin.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: &bucket})
	require.NoError(t, err)
	for k, v := range map[string]string{"ENDPOINT": endpoint, "BUCKET": bucket, "REGION": "us-east-1", "ACCESS_KEY": key, "SECRET_KEY": secret} {
		t.Setenv("ROCK_S3_"+k, v)
	}
	r.SnapshotObjects, err = objectstore.Load()
	require.NoError(t, err)
	meta, err := r.EnsureGitSnapshot(ctx, p, "main", snapshotCommit, "", user, func(w io.Writer) (repobrowse.SourceTree, error) { return snapshotExport(w, "Dockerfile") })
	require.NoError(t, err)
	objects, err := admin.ListObjectsV2(ctx, &s3.ListObjectsV2Input{Bucket: &bucket})
	require.NoError(t, err)
	require.Len(t, objects.Contents, 2)
	require.Error(t, r.SnapshotObjects.Create(ctx, aws.ToString(objects.Contents[0].Key), strings.NewReader("replacement")))
	stop()
	stop = start()
	wait()
	t.Setenv("ROCK_SOURCE_ROOT", t.TempDir())
	r = NewRepository(r.db)
	r.SnapshotObjects, err = objectstore.Load()
	require.NoError(t, err)
	got, f, err := r.OpenGitSnapshot(ctx, p, meta.ID)
	require.NoError(t, err)
	defer f.Close()
	require.Equal(t, meta, got)
	require.NoError(t, repobrowse.WriteDockerContext(ctx, f, meta.TreeDigest, ".", "Dockerfile", io.Discard))
}
