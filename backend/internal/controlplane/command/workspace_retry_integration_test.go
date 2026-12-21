package command

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/workspace"
)

func TestWorkspaceRetryChecksOwnerVersionAndStateAndReplaysWithoutExtraEvent(t *testing.T) {
	f, ctx := newEnvironmentFixture(t), context.Background()
	_, err := f.service.CreateProject(ctx, f.owner, "project", CreateProject{TeamID: f.teamID, Slug: "api", RepositoryURL: "https://example.com/rock/api.git"})
	require.NoError(t, err)
	projects, err := f.repo.ListProjects(ctx, f.teamID)
	require.NoError(t, err)
	_, err = f.service.CreateWorkspace(ctx, f.owner, "workspace", CreateWorkspace{TeamID: f.teamID, ProjectID: projects[0].ID, SourceBranch: "main", SourceCommit: strings.Repeat("a", 40), WorkBranch: "work/retry", ImageReference: "registry.example.com/go@sha256:" + strings.Repeat("b", 64)})
	require.NoError(t, err)
	values, err := f.repo.ListWorkspaces(ctx, f.teamID, projects[0].ID)
	require.NoError(t, err)
	w := values[0]
	input := RetryWorkspace{TeamID: f.teamID, ProjectID: w.ProjectID, WorkspaceID: w.ID, ExpectedVersion: w.Version}
	_, err = f.service.RetryWorkspace(ctx, f.owner, "not-failed", input)
	require.ErrorIs(t, err, ErrWorkspaceStateConflict)
	require.NoError(t, f.db.Table("workspaces").Where("id = ?", w.ID.String()).Update("status", workspace.StatusFailed).Error)
	_, err = f.service.RetryWorkspace(ctx, f.peer, "peer", input)
	require.ErrorIs(t, err, ErrWorkspaceOwnerRequired)
	foreign := input
	foreign.ProjectID = uuid.New()
	_, err = f.service.RetryWorkspace(ctx, f.admin, "wrong-project", foreign)
	require.ErrorIs(t, err, ErrWorkspaceNotFound)
	stale := input
	stale.ExpectedVersion = 99
	_, err = f.service.RetryWorkspace(ctx, f.owner, "stale", stale)
	require.ErrorIs(t, err, ErrConcurrentModification)
	before := commandTableCount(t, f.db, "outbox_messages")
	op, err := f.service.RetryWorkspace(ctx, f.owner, "retry", input)
	require.NoError(t, err)
	replay, err := f.service.RetryWorkspace(ctx, f.owner, "retry", input)
	require.NoError(t, err)
	require.Equal(t, op.ID, replay.ID)
	require.Equal(t, before+1, commandTableCount(t, f.db, "outbox_messages"))
	current, err := f.repo.FindWorkspace(ctx, w.ID)
	require.NoError(t, err)
	require.Equal(t, workspace.StatusRequested, current.Status)
	require.Equal(t, w.Version+1, current.Version)
	require.Equal(t, w.ImageReference, current.ImageReference)
}
