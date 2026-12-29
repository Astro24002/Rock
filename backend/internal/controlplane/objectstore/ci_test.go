package objectstore

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestTransferRetry(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "PUT":
			if r.Header.Get("If-None-Match") != "*" {
				t.Error("missing immutable write precondition")
			}
			w.WriteHeader(http.StatusPreconditionFailed)
		case "GET":
			io.WriteString(w, "archive")
		default:
			t.Errorf("unexpected method %s", r.Method)
		}
	}))
	defer server.Close()
	for key, val := range map[string]string{"ENDPOINT": server.URL, "REGION": "us-east-1", "BUCKET": "ci-test", "ACCESS_KEY": "test-user", "SECRET_KEY": "test-only"} {
		t.Setenv("ROCK_CI_S3_"+key, val)
	}
	t.Setenv("ROCK_S3_ACCESS_KEY", "source-user")
	t.Setenv("ROCK_S3_BUCKET", "ci-test")
	_, err := LoadTransfers()
	require.Error(t, err)
	t.Setenv("ROCK_S3_BUCKET", "sources")
	store, err := LoadTransfers()
	require.NoError(t, err)
	created := time.Now().Add(-time.Minute).UTC().Truncate(time.Second)
	const key = "runs/v1/test/context.tar.gz"
	first, err := store.Stage(t.Context(), key, []byte("archive"), created)
	require.NoError(t, err)
	u, err := url.Parse(first)
	require.NoError(t, err)
	require.Equal(t, "/ci-test/"+key, u.Path)
	require.Equal(t, created.Format("20060102T150405Z"), u.Query().Get("X-Amz-Date"))
	require.Equal(t, "1200", u.Query().Get("X-Amz-Expires"))
	again, err := store.Stage(t.Context(), key, []byte("archive"), created)
	require.NoError(t, err)
	require.Equal(t, first, again)
	for _, conflict := range []string{"archiv", "archives", "wrong!!"} {
		_, err = store.Stage(t.Context(), key, []byte(conflict), created)
		require.Error(t, err)
	}
	_, err = store.Stage(t.Context(), key, []byte("archive"), created.Add(-20*time.Minute))
	require.Error(t, err)
}

// Opt-in smoke test against a dedicated development bucket through port-forward.
func TestLocalCITransfer(t *testing.T) {
	if os.Getenv("ROCK_CI_TRANSFER_DRILL") != "local" || !strings.HasPrefix(os.Getenv("ROCK_CI_S3_ENDPOINT"), "http://127.0.0.1:") {
		t.Skip("local MinIO only")
	}
	store, err := LoadTransfers()
	require.NoError(t, err)
	prefix := "runs/v1/" + uuid.NewString() + "/"
	ctx := t.Context()
	data := bytes.Repeat([]byte("sample"), 1<<20)
	created := time.Now().UTC()
	var first string
	for _, name := range []string{"a", "b"} {
		key := prefix + name
		defer func() { require.NoError(t, store.Remove(ctx, key)) }()
		signed, err := store.Stage(ctx, key, data, created)
		require.NoError(t, err)
		again, err := store.Stage(ctx, key, data, created)
		require.NoError(t, err)
		require.True(t, signed == again)
		if name == "a" {
			first = signed
		}
	}
	for name, status := range map[string]int{"a": 200, "b": 403} {
		resp, err := http.Get(strings.Replace(first, prefix+"a", prefix+name, 1))
		if err != nil {
			t.Fatal("GET failed")
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, int64(len(data))+1))
		resp.Body.Close()
		require.NoError(t, err)
		require.Equal(t, status, resp.StatusCode)
		if status == 200 {
			require.True(t, bytes.Equal(data, body))
		}
	}
}
