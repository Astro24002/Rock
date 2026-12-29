package repobrowse

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/project"
)

type testLocalStore struct {
	*testSource
	mu        sync.Mutex
	value     *LocalState
	key       string
	attempted time.Time
}

func (s *testLocalStore) ReadLocal(_ context.Context, p project.Project) (*LocalState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.value == nil || s.key != ConfigKey(p) {
		return nil, nil
	}
	value := *s.value
	return &value, nil
}
func (s *testLocalStore) SaveLocal(_ context.Context, p project.Project, value LocalState) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.value, s.key, s.attempted = &value, ConfigKey(p), value.Overview.FetchedAt
	return nil
}
func (s *testLocalStore) RecordSyncFailure(_ context.Context, p project.Project, at time.Time, code string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.value != nil && s.key == ConfigKey(p) {
		s.attempted = at
		s.value.Overview.LastSyncError = code
		s.value.Overview.NextSyncAt = at.Add(SyncInterval)
	}
	return nil
}
func (s *testLocalStore) DueRepositories(_ context.Context, before time.Time) ([]SyncTarget, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.value == nil || s.attempted.After(before) {
		return nil, nil
	}
	return []SyncTarget{{TeamID: s.access.Project.TeamID, ProjectID: s.access.Project.ID}}, nil
}
func (s *testLocalStore) SyncAccess(ctx context.Context, team, id uuid.UUID) (Access, error) {
	return s.Load(ctx, uuid.Nil, team, id)
}

type countedTransport struct {
	base  http.RoundTripper
	calls atomic.Int64
}

func (c *countedTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	c.calls.Add(1)
	return c.base.RoundTrip(r)
}

func advanceRemote(t *testing.T, root string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(root, "source", "README.md"), []byte("New tip\n"), 0600))
	gitCommand(t, filepath.Join(root, "source"), "commit", "-am", "New tip")
	gitCommand(t, filepath.Join(root, "source"), "push", filepath.Join(root, "private.git"), "main")
}

func TestRemoteDefaultChangesWhileMainStillExists(t *testing.T) {
	s, source, root, _ := browserFixture(t)
	store := &testLocalStore{testSource: source}
	s.source = store
	ctx := context.Background()
	actor, team, id := uuid.New(), source.access.Project.TeamID, source.access.Project.ID
	initial, err := s.Read(ctx, actor, team, id, "", false)
	require.NoError(t, err)
	require.Equal(t, "main", initial.Branch)
	repo := filepath.Join(root, "private.git")
	gitCommand(t, repo, "branch", "dev", "main~1")
	gitCommand(t, repo, "symbolic-ref", "HEAD", "refs/heads/dev")
	fresh, err := s.Read(ctx, actor, team, id, "", true)
	require.NoError(t, err)
	require.Equal(t, "dev", fresh.DefaultBranch)
	require.Equal(t, "dev", fresh.MainBranch)
	require.Equal(t, "dev", fresh.Branch)
	require.Equal(t, "dev", fresh.Branches[0].Name)
	require.NotEqual(t, initial.Commit.SHA, fresh.Commit.SHA)
	// Simulate a pre-fix persisted cache, with no working network transport.
	store.value.Overview.MainBranch = "main"
	store.value.Overview.sortBranches()
	restarted := New(store)
	cached, err := restarted.Read(ctx, actor, team, id, "", false)
	require.NoError(t, err)
	require.Equal(t, "dev", cached.Branches[0].Name)
	require.Equal(t, fresh.Commit.SHA, cached.Commit.SHA)
	require.Equal(t, "main", store.value.Overview.Branches[0].Name)
	explicit, err := restarted.Read(ctx, actor, team, id, "main", false)
	require.NoError(t, err)
	require.Equal(t, "dev", explicit.MainBranch)
	require.Equal(t, initial.Commit.SHA, explicit.Commit.SHA)
}

func TestLocalReadsAndBranchSwitchesNeverContactGitUntilForced(t *testing.T) {
	s, source, root, server := browserFixture(t)
	store := &testLocalStore{testSource: source}
	s.source = store
	transport := &countedTransport{base: server.Client().Transport}
	s.engine = newEngine(transport)
	ctx := context.Background()
	actor, team, id := uuid.New(), source.access.Project.TeamID, source.access.Project.ID
	initial, err := s.Read(ctx, actor, team, id, "", false)
	require.NoError(t, err)
	require.False(t, initial.Cached)
	require.Equal(t, initial.FetchedAt.Add(30*time.Minute), initial.NextSyncAt)
	requests := transport.calls.Load()
	require.Positive(t, requests)
	advanceRemote(t, root)
	for _, branch := range []string{"", "main", "feature/test"} {
		view, err := s.Read(ctx, actor, team, id, branch, false)
		require.NoError(t, err)
		require.True(t, view.Cached)
		require.Equal(t, initial.Commit.SHA, view.Commit.SHA)
		require.Len(t, view.Commits, 2, "other branches must retain history, not only their tip")
	}
	_, err = s.Read(ctx, actor, team, id, "missing", false)
	require.ErrorIs(t, err, ErrNotFound)
	require.Equal(t, requests, transport.calls.Load())
	source.err = ErrDenied
	_, err = s.Read(ctx, actor, team, id, "", false)
	require.ErrorIs(t, err, ErrDenied, "cache hits still require membership")
	source.err = nil
	fresh, err := s.Read(ctx, actor, team, id, "main", true)
	require.NoError(t, err)
	require.False(t, fresh.Cached)
	require.NotEqual(t, initial.Commit.SHA, fresh.Commit.SHA)
	require.Len(t, fresh.Commits, 3)
	require.Greater(t, transport.calls.Load(), requests)
	// A restarted service uses persisted metadata without a trusted remote transport.
	restarted := New(store)
	view, err := restarted.Read(ctx, actor, team, id, "", false)
	require.NoError(t, err)
	require.Equal(t, fresh.Commit.SHA, view.Commit.SHA)
	source.access.Project.ConfigVersion++
	_, err = restarted.Read(ctx, actor, team, id, "", false)
	require.ErrorIs(t, err, ErrConnection, "a configuration change invalidates old local data")
}

func TestBackgroundSyncAfterThirtyMinutesAndFailureRetainsLocalState(t *testing.T) {
	s, source, root, server := browserFixture(t)
	store := &testLocalStore{testSource: source}
	s.source = store
	transport := &countedTransport{base: server.Client().Transport}
	s.engine = newEngine(transport)
	ctx := context.Background()
	actor, team, id := uuid.New(), source.access.Project.TeamID, source.access.Project.ID
	initial, err := s.Read(ctx, actor, team, id, "", false)
	require.NoError(t, err)
	requests := transport.calls.Load()
	advanceRemote(t, root)
	s.SyncDue(ctx, initial.FetchedAt.Add(29*time.Minute))
	require.Equal(t, requests, transport.calls.Load())
	// Even overdue reads use local data; the scheduler initiates remote access.
	store.attempted = time.Now().Add(-31 * time.Minute)
	view, err := s.Read(ctx, actor, team, id, "", false)
	require.NoError(t, err)
	require.Equal(t, initial.Commit.SHA, view.Commit.SHA)
	require.Equal(t, requests, transport.calls.Load())
	s.SyncDue(ctx, time.Now())
	view, err = s.Read(ctx, actor, team, id, "", false)
	require.NoError(t, err)
	require.NotEqual(t, initial.Commit.SHA, view.Commit.SHA)
	require.Len(t, view.Commits, 3)
	fresh := view
	store.attempted = time.Now().Add(-31 * time.Minute)
	source.access.Secret = []byte("wrong-secret")
	s.SyncDue(ctx, time.Now())
	source.access.Secret = []byte("fixture-secret")
	requests = transport.calls.Load()
	view, err = s.Read(ctx, actor, team, id, "", false)
	require.NoError(t, err)
	require.Equal(t, fresh.Commit.SHA, view.Commit.SHA)
	require.Equal(t, fresh.FetchedAt, view.FetchedAt)
	require.Equal(t, "REPOSITORY_CREDENTIAL_UNAVAILABLE", view.LastSyncError)
	s.SyncDue(ctx, time.Now())
	require.Equal(t, requests, transport.calls.Load(), "failed syncs retry after the next interval")
	_, err = s.Read(ctx, actor, team, id, "", true)
	require.NoError(t, err)
	view, err = s.Read(ctx, actor, team, id, "", false)
	require.NoError(t, err)
	require.Empty(t, view.LastSyncError)
}

type gatedTransport struct {
	base    http.RoundTripper
	started chan struct{}
	release chan struct{}
	once    sync.Once
}

func (g *gatedTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	g.once.Do(func() { close(g.started) })
	select {
	case <-g.release:
		return g.base.RoundTrip(r)
	case <-r.Context().Done():
		return nil, r.Context().Err()
	}
}

func TestLocalReadsDoNotWaitForRemoteSyncAndConcurrentSyncCanCancel(t *testing.T) {
	s, source, _, server := browserFixture(t)
	ctx := context.Background()
	actor, team, id := uuid.New(), source.access.Project.TeamID, source.access.Project.ID
	initial, err := s.Read(ctx, actor, team, id, "", false)
	require.NoError(t, err)
	gate := &gatedTransport{base: server.Client().Transport, started: make(chan struct{}), release: make(chan struct{})}
	s.engine = newEngine(gate)
	done := make(chan error, 1)
	go func() { _, err := s.Read(ctx, actor, team, id, "", true); done <- err }()
	defer func() { close(gate.release); require.NoError(t, <-done) }()
	select {
	case <-gate.started:
	case <-time.After(3 * time.Second):
		t.Fatal("remote sync did not start")
	}
	view, err := s.Read(ctx, actor, team, id, "", false)
	require.NoError(t, err)
	require.Equal(t, initial.Commit.SHA, view.Commit.SHA)
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	_, err = s.Read(cancelled, actor, team, id, "", true)
	require.ErrorIs(t, err, context.Canceled)
}
