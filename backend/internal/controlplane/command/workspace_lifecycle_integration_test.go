package command

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/workspace"
)

func TestWorkspaceLifecyclePermissionsCASReplayAndRetryAction(t *testing.T) {
	f, ctx := newEnvironmentFixture(t), context.Background()
	_, err := f.service.CreateProject(ctx, f.owner, "project", CreateProject{TeamID: f.teamID, Slug: "lifecycle", RepositoryURL: "https://example.com/rock/lifecycle.git"})
	require.NoError(t, err)
	projects, err := f.repo.ListProjects(ctx, f.teamID)
	require.NoError(t, err)
	_, err = f.service.CreateWorkspace(ctx, f.owner, "workspace", CreateWorkspace{TeamID: f.teamID, ProjectID: projects[0].ID, SourceBranch: "main", SourceCommit: strings.Repeat("a", 40), WorkBranch: "work/lifecycle", ImageReference: "example.com/ide@sha256:" + strings.Repeat("b", 64), Note: "preserve note"})
	require.NoError(t, err)
	values, err := f.repo.ListWorkspaces(ctx, f.teamID, projects[0].ID)
	require.NoError(t, err)
	w := values[0]
	input := WorkspaceLifecycle{TeamID: f.teamID, ProjectID: w.ProjectID, WorkspaceID: w.ID, ExpectedVersion: w.Version, Action: workspace.ActionPause}
	_, err = f.service.ChangeWorkspaceLifecycle(ctx, f.owner, "not-ready", input)
	require.ErrorIs(t, err, ErrWorkspaceStateConflict)
	runtime := workspace.Runtime{Backend: "docker", InstanceID: strings.Repeat("c", 64), VolumeName: "volume", CodeReady: true, VolumeReady: true, IDEReady: true, SSHReady: true}
	data, err := json.Marshal(runtime)
	require.NoError(t, err)
	require.NoError(t, f.db.Table("workspaces").Where("id = ?", w.ID.String()).Updates(map[string]any{"status": workspace.StatusReady, "runtime_details": data}).Error)
	_, err = f.service.ChangeWorkspaceLifecycle(ctx, f.peer, "peer", input)
	require.ErrorIs(t, err, ErrWorkspaceOwnerRequired)
	foreign := input
	foreign.TeamID = uuid.New()
	_, err = f.service.ChangeWorkspaceLifecycle(ctx, f.owner, "foreign", foreign)
	require.Error(t, err)
	foreign = input
	foreign.ProjectID = uuid.New()
	_, err = f.service.ChangeWorkspaceLifecycle(ctx, f.admin, "foreign-project", foreign)
	require.ErrorIs(t, err, ErrWorkspaceNotFound)
	stale := input
	stale.ExpectedVersion = 999
	_, err = f.service.ChangeWorkspaceLifecycle(ctx, f.owner, "stale", stale)
	require.ErrorIs(t, err, ErrConcurrentModification)
	before := commandTableCount(t, f.db, "outbox_messages")
	op, err := f.service.ChangeWorkspaceLifecycle(ctx, f.owner, "pause", input)
	require.NoError(t, err)
	replay, err := f.service.ChangeWorkspaceLifecycle(ctx, f.owner, "pause", input)
	require.NoError(t, err)
	require.Equal(t, op.ID, replay.ID)
	require.Equal(t, before+1, commandTableCount(t, f.db, "outbox_messages"))
	current, err := f.repo.FindWorkspace(ctx, w.ID)
	require.NoError(t, err)
	require.Equal(t, workspace.StatusPausing, current.Status)
	require.NotEmpty(t, current.Runtime.AccessGeneration)
	require.Equal(t, w.Note, current.Note)
	require.Equal(t, w.ImageReference, current.ImageReference)
	input.ExpectedVersion = current.Version
	input.Action = workspace.ActionRecycle
	_, err = f.service.ChangeWorkspaceLifecycle(ctx, f.admin, "during-pause", input)
	require.ErrorIs(t, err, ErrWorkspaceStateConflict)
	require.NoError(t, f.db.Table("workspaces").Where("id = ?", w.ID.String()).Update("status", workspace.StatusFailed).Error)
	_, err = f.service.RetryWorkspace(ctx, f.owner, "retry-pause", RetryWorkspace{TeamID: f.teamID, ProjectID: w.ProjectID, WorkspaceID: w.ID, ExpectedVersion: current.Version})
	require.NoError(t, err)
	retried, err := f.repo.FindWorkspace(ctx, w.ID)
	require.NoError(t, err)
	require.Equal(t, workspace.StatusPausing, retried.Status)
	require.NotEqual(t, current.Runtime.AccessGeneration, retried.Runtime.AccessGeneration)
	var event struct{ EventType string }
	require.NoError(t, f.db.Table("outbox_messages").Where("aggregate_id = ? AND event_type = ?", w.ID.String(), "workspace.pause_requested").First(&event).Error)
	require.NoError(t, f.db.Table("workspaces").Where("id = ?", w.ID.String()).Update("status", workspace.StatusPaused).Error)
	input.ExpectedVersion = retried.Version
	input.Action = workspace.ActionResume
	_, err = f.service.ChangeWorkspaceLifecycle(ctx, f.admin, "resume", input)
	require.NoError(t, err)
	current, err = f.repo.FindWorkspace(ctx, w.ID)
	require.NoError(t, err)
	require.Equal(t, workspace.StatusResuming, current.Status)
	require.NoError(t, f.db.Table("workspaces").Where("id = ?", w.ID.String()).Update("status", workspace.StatusReady).Error)
	input.ExpectedVersion = current.Version
	input.Action = workspace.ActionRecycle
	_, err = f.service.ChangeWorkspaceLifecycle(ctx, f.owner, "recycle", input)
	require.NoError(t, err)
	current, err = f.repo.FindWorkspace(ctx, w.ID)
	require.NoError(t, err)
	require.Equal(t, workspace.StatusRecycling, current.Status)
	require.Equal(t, w.Note, current.Note)
}
