package persistence

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/project"
	"rock/internal/controlplane/repobrowse"
)

func TestProjectActivityUsesLatestRunForBranchAndStatus(t *testing.T) {
	r, workspace, now := runtimeFixture(t)
	ctx := context.Background()
	p, err := r.FindProject(ctx, workspace.ProjectID)
	require.NoError(t, err)
	for i, status := range []string{"succeeded", "failed"} {
		run := projectCIRunRow{
			ID: []string{"first", "second"}[i], ProjectID: p.ID.String(), TeamID: p.TeamID.String(),
			Status: status, Branch: []string{"main", "dev"}[i], CreatedAt: now.Add(time.Duration(i) * time.Minute),
			Configuration: []byte("{}"), Result: []byte("{}"),
		}
		require.NoError(t, r.db.Create(&run).Error)
	}
	activity, err := r.ProjectActivity(ctx, p.TeamID, []project.Project{p})
	require.NoError(t, err)
	entry := activity[p.ID.String()].Integration
	require.NotNil(t, entry)
	require.Equal(t, "dev", entry.Value)
	require.Equal(t, "failed", entry.Status)
}

func TestRepositoryDefaultFromCurrentCacheOnly(t *testing.T) {
	r, workspace, now := runtimeFixture(t)
	ctx := context.Background()
	p, err := r.FindProject(ctx, workspace.ProjectID)
	require.NoError(t, err)
	source := NewRepositoryBrowserSource(r, nil)
	state := repobrowse.LocalState{Overview: repobrowse.Overview{
		FetchedAt: now, MainBranch: "main", DefaultBranch: "dev",
		Branches: []repobrowse.Branch{{Name: "main"}, {Name: "dev"}},
	}}
	require.NoError(t, source.SaveLocal(ctx, p, state))
	activity, err := r.ProjectActivity(ctx, p.TeamID, []project.Project{p})
	require.NoError(t, err)
	require.Equal(t, "dev", activity[p.ID.String()].RepositoryDefault)
	p.ConfigVersion++
	activity, err = r.ProjectActivity(ctx, p.TeamID, []project.Project{p})
	require.NoError(t, err)
	require.Empty(t, activity[p.ID.String()].RepositoryDefault)
}

func TestRepositoryLocalStatePersistsAndTracksBackgroundSync(t *testing.T) {
	r, workspace, now := runtimeFixture(t)
	ctx := context.Background()
	source := NewRepositoryBrowserSource(r, nil)
	p, err := r.FindProject(ctx, workspace.ProjectID)
	require.NoError(t, err)
	value, err := source.ReadLocal(ctx, p)
	require.NoError(t, err)
	require.Nil(t, value)
	state := repobrowse.LocalState{Overview: repobrowse.Overview{FetchedAt: now, MainBranch: "main"}, Histories: map[string]repobrowse.History{"main": {Commits: []repobrowse.Commit{{SHA: "local-commit", Message: "Committed locally"}}}}}
	require.NoError(t, source.SaveLocal(ctx, p, state))
	restarted := NewRepositoryBrowserSource(NewRepository(r.db), nil)
	value, err = restarted.ReadLocal(ctx, p)
	require.NoError(t, err)
	require.Equal(t, state.Histories, value.Histories)
	require.WithinDuration(t, now.Add(30*time.Minute), value.Overview.NextSyncAt, time.Millisecond)
	targets, err := restarted.DueRepositories(ctx, now.Add(-time.Second))
	require.NoError(t, err)
	require.Empty(t, targets)
	targets, err = restarted.DueRepositories(ctx, now.Add(time.Second))
	require.NoError(t, err)
	require.Len(t, targets, 1)
	require.Equal(t, p.ID, targets[0].ProjectID)
	require.NoError(t, restarted.RecordSyncFailure(ctx, p, now.Add(time.Minute), "REPOSITORY_SYNC_FAILED"))
	value, err = restarted.ReadLocal(ctx, p)
	require.NoError(t, err)
	require.Equal(t, "local-commit", value.Histories["main"].Commits[0].SHA)
	require.Equal(t, "REPOSITORY_SYNC_FAILED", value.Overview.LastSyncError)
	require.WithinDuration(t, now, value.Overview.FetchedAt, time.Millisecond)
	require.WithinDuration(t, now.Add(31*time.Minute), value.Overview.NextSyncAt, time.Millisecond)
	p.ConfigVersion++
	value, err = restarted.ReadLocal(ctx, p)
	require.NoError(t, err)
	require.Nil(t, value)
	require.ErrorIs(t, restarted.SaveLocal(ctx, p, state), repobrowse.ErrExpired)
}
