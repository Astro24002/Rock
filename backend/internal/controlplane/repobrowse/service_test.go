package repobrowse

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/project"
)

type testSource struct {
	access Access
	err    error
}

func (s *testSource) Load(_ context.Context, _, team, id uuid.UUID) (Access, error) {
	if s.err != nil {
		return Access{}, s.err
	}
	if team != s.access.Project.TeamID || id != s.access.Project.ID {
		return Access{}, ErrNotFound
	}
	a := s.access
	a.Secret = append([]byte(nil), a.Secret...)
	return a, nil
}
func gitCommand(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0")
	data, err := cmd.CombinedOutput()
	require.NoError(t, err, string(data))
	return strings.TrimSpace(string(data))
}
func browserFixture(t *testing.T) (*Service, *testSource, string, *httptest.Server) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git required for smart HTTPS fixture")
	}
	root := t.TempDir()
	gitCommand(t, root, "init", "--initial-branch=main", "source")
	source := filepath.Join(root, "source")
	gitCommand(t, source, "config", "user.email", "fixture@example.com")
	gitCommand(t, source, "config", "user.name", "Fixture Author")
	require.NoError(t, os.Mkdir(filepath.Join(source, "docs"), 0700))
	for name, data := range map[string][]byte{"README.md": []byte("First commit\n"), "docs/test.html": []byte("<script>window.injected=true</script>\n"), "binary.dat": {0, 1, 2}, "large.txt": bytes.Repeat([]byte("x"), 300*1024)} {
		require.NoError(t, os.WriteFile(filepath.Join(source, name), data, 0600))
	}
	require.NoError(t, os.Symlink("/etc/passwd", filepath.Join(source, "link")))
	gitCommand(t, source, "add", ".")
	gitCommand(t, source, "commit", "-m", "Initial commit")
	require.NoError(t, os.WriteFile(filepath.Join(source, "README.md"), []byte("Current committed version\n"), 0600))
	gitCommand(t, source, "commit", "-am", "Update readme")
	gitCommand(t, source, "branch", "feature/test")
	gitCommand(t, root, "clone", "--bare", source, "private.git")
	gitCommand(t, root, "init", "--bare", "--initial-branch=main", "empty.git")
	backend := filepath.Join(gitCommand(t, root, "--exec-path"), "git-http-backend")
	cgiHandler := &cgi.Handler{Path: backend, Dir: root, Env: []string{"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1", "REMOTE_USER=reader"}}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/redirect.git/") {
			http.Redirect(w, r, "https://example.invalid/capture", http.StatusFound)
			return
		}
		username, password, ok := r.BasicAuth()
		if !ok || username != "reader" || password != "fixture-secret" {
			w.Header().Set("WWW-Authenticate", `Basic realm="fixture"`)
			w.WriteHeader(401)
			return
		}
		cgiHandler.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	p := project.Project{ID: uuid.New(), TeamID: uuid.New(), RepositoryURL: server.URL + "/private.git", DefaultBranch: "main", ConfigVersion: 1}
	s := &testSource{access: Access{Project: p, Username: "reader", Secret: []byte("fixture-secret")}}
	service := New(s)
	service.engine = newEngine(server.Client().Transport)
	return service, s, root, server
}

func TestHTTPSRepositorySnapshotAndContent(t *testing.T) {
	s, source, root, _ := browserFixture(t)
	ctx := context.Background()
	actor, team, id := uuid.New(), source.access.Project.TeamID, source.access.Project.ID
	view, err := s.Inspect(ctx, actor, team, id, "")
	require.NoError(t, err)
	require.Equal(t, "main", view.Branch)
	require.Equal(t, "main", view.DefaultBranch)
	require.Len(t, view.Branches, 2)
	require.Len(t, view.Commits, 2)
	require.Equal(t, "Update readme", view.Commit.Message)
	require.False(t, view.HistoryLimited)
	tree, err := s.Tree(ctx, actor, team, id, view.SnapshotID, "")
	require.NoError(t, err)
	require.Len(t, tree.Entries, 5)
	require.Equal(t, "directory", tree.Entries[0].Kind)
	file, err := s.Blob(ctx, actor, team, id, view.SnapshotID, "README.md")
	require.NoError(t, err)
	require.Equal(t, "Current committed version\n", file.Content)
	require.Equal(t, view.Commit.SHA, file.Commit)
	for name, preview := range map[string]string{"binary.dat": "binary", "large.txt": "too_large", "link": "symlink"} {
		value, err := s.Blob(ctx, actor, team, id, view.SnapshotID, name)
		require.NoError(t, err)
		require.Equal(t, preview, value.Preview)
		require.Empty(t, value.Content)
	}
	xss, err := s.Blob(ctx, actor, team, id, view.SnapshotID, "docs/test.html")
	require.NoError(t, err)
	require.Equal(t, "<script>window.injected=true</script>\n", xss.Content)
	for _, name := range []string{"../secret", "/etc/passwd", "docs/../README.md", "docs\\test", "."} {
		_, err = s.Tree(ctx, actor, team, id, view.SnapshotID, name)
		require.ErrorIs(t, err, ErrInvalid)
	}
	_, err = s.Blob(ctx, actor, team, id, view.SnapshotID, "missing")
	require.ErrorIs(t, err, ErrNotFound)
	_, err = s.Tree(ctx, actor, uuid.New(), id, view.SnapshotID, "")
	require.ErrorIs(t, err, ErrNotFound)
	// Advancing a branch never changes the data in an already returned snapshot.
	require.NoError(t, os.WriteFile(filepath.Join(root, "source", "README.md"), []byte("New tip\n"), 0600))
	gitCommand(t, filepath.Join(root, "source"), "commit", "-am", "New tip")
	gitCommand(t, filepath.Join(root, "source"), "push", filepath.Join(root, "private.git"), "main")
	file, err = s.Blob(ctx, actor, team, id, view.SnapshotID, "README.md")
	require.NoError(t, err)
	require.Equal(t, "Current committed version\n", file.Content)
	fresh, err := s.Inspect(ctx, actor, team, id, "main")
	require.NoError(t, err)
	require.NotEqual(t, view.Commit.SHA, fresh.Commit.SHA)
	source.err = ErrDenied
	_, err = s.Tree(ctx, actor, team, id, view.SnapshotID, "")
	require.ErrorIs(t, err, ErrDenied)
	source.err = ErrCredential
	_, err = s.Blob(ctx, actor, team, id, view.SnapshotID, "README.md")
	require.ErrorIs(t, err, ErrCredential)
	source.err = nil
	source.access.Project.ConfigVersion++
	_, err = s.Tree(ctx, actor, team, id, view.SnapshotID, "")
	require.ErrorIs(t, err, ErrExpired)
}

func TestHTTPSRepositoryFailuresAndEmpty(t *testing.T) {
	s, source, _, server := browserFixture(t)
	ctx := context.Background()
	actor, team, id := uuid.New(), source.access.Project.TeamID, source.access.Project.ID
	_, err := s.Inspect(ctx, actor, team, id, "missing")
	require.ErrorIs(t, err, ErrNotFound)
	source.access.Secret = []byte("wrong-secret")
	_, err = s.Inspect(ctx, actor, team, id, "")
	require.ErrorIs(t, err, ErrAuthentication)
	require.NotContains(t, err.Error(), "wrong-secret")
	source.access.Secret = []byte("fixture-secret")
	s.engine = newEngine(nil)
	_, err = s.Inspect(ctx, actor, team, id, "")
	require.ErrorIs(t, err, ErrConnection, "untrusted TLS must fail")
	s.engine = newEngine(server.Client().Transport)
	source.access.Project.RepositoryURL = server.URL + "/redirect.git"
	_, err = s.Inspect(ctx, actor, team, id, "")
	require.ErrorIs(t, err, ErrConnection)
	source.access.Project.RepositoryURL = server.URL + "/empty.git"
	empty, err := s.Inspect(ctx, actor, team, id, "")
	require.NoError(t, err)
	require.True(t, empty.Empty)
	require.Empty(t, empty.SnapshotID)
	source.access.Project.RepositoryURL = "file:///etc"
	_, err = s.Inspect(ctx, actor, team, id, "")
	require.ErrorIs(t, err, ErrInvalid)
	s.slots <- struct{}{}
	s.slots <- struct{}{}
	_, err = s.Inspect(ctx, actor, team, id, "")
	require.ErrorIs(t, err, ErrBusy)
}

func TestSnapshotExpiryEvictionAndPackLimits(t *testing.T) {
	s, source, _, _ := browserFixture(t)
	ctx := context.Background()
	actor, team, id := uuid.New(), source.access.Project.TeamID, source.access.Project.ID
	view, err := s.Inspect(ctx, actor, team, id, "")
	require.NoError(t, err)
	s.snapshots[0].expires = time.Now().Add(-time.Second)
	_, err = s.Tree(ctx, actor, team, id, view.SnapshotID, "")
	require.ErrorIs(t, err, ErrExpired)
	store := newLimitedStorage(ctx)
	writer, err := store.PackfileWriter()
	require.NoError(t, err)
	_, err = io.Copy(writer, io.LimitReader(&zeroReader{}, 32*1024*1024+1))
	require.ErrorIs(t, err, ErrLimit)
	// A tiny compressed pack can declare an object too large to decode safely.
	bad := []byte{'P', 'A', 'C', 'K', 0, 0, 0, 2, 0, 0, 0, 1, 0xb0, 0x80, 0x80, 0x80, 0x01}
	w := &packWriter{store: newLimitedStorage(ctx)}
	_, err = w.Write(bad)
	require.NoError(t, err)
	require.ErrorIs(t, w.Close(), ErrLimit)
}

type zeroReader struct{}

func (*zeroReader) Read(p []byte) (int, error) { clear(p); return len(p), nil }
