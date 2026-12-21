package persistence

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/outbox"
	"rock/internal/controlplane/workspace"
	"rock/internal/controlplane/workspaceruntime"
)

type lifecycleTestProvider struct {
	t      *testing.T
	action workspace.Action
}

func (p lifecycleTestProvider) Provision(context.Context, workspaceruntime.Input, func(workspace.Runtime) error) (workspace.Runtime, error) {
	p.t.Fatal("lifecycle must not prepare code or provision a replacement")
	return workspace.Runtime{}, nil
}

func (p lifecycleTestProvider) ChangeLifecycle(_ context.Context, in workspaceruntime.Input, action workspace.Action, observe func(workspace.Runtime) error) (workspace.Runtime, error) {
	require.Equal(p.t, p.action, action)
	value := in.Workspace.Runtime
	// Runtime adapters cannot replace the access generation controlled by commands.
	value.AccessGeneration = "untrusted-provider-value"
	value.IDEReady, value.SSHReady = action == workspace.ActionResume, action == workspace.ActionResume
	if action == workspace.ActionRecycle {
		value.InstanceID = ""
	}
	require.NoError(p.t, observe(value))
	return value, nil
}

func queueRuntimeTestAction(t *testing.T, repo *Repository, w workspace.Workspace, action workspace.Action) {
	t.Helper()
	now, ctx := time.Now().UTC(), context.Background()
	require.NoError(t, repo.QueueWorkspaceAction(ctx, w, w.Version, action, now))
	op := testOperation(w.OwnerUserID.String(), string(action), now)
	op.Type, op.Status = operation.Type("workspace."+string(action)), operation.StatusSucceeded
	op.TeamID = &w.TeamID
	require.NoError(t, repo.CreateOperation(ctx, op))
	event := testOutbox(op.ID, now)
	event.EventType = outbox.EventType("workspace." + string(action) + "_requested")
	event.AggregateType, event.AggregateID = outbox.AggregateTypeWorkspace, w.ID
	require.NoError(t, repo.CreateOutbox(ctx, event))
}

func TestWorkspaceWorkerLifecyclePreservesIdentityMetadataAndAccessGeneration(t *testing.T) {
	repo, w, now := runtimeFixture(t)
	ctx := context.Background()
	claim, err := repo.ClaimWorkspaceRuntime(ctx, now, time.Minute)
	require.NoError(t, err)
	ready := workspace.Runtime{Backend: "docker", InstanceID: "same-instance", VolumeName: "same-volume", CodeReady: true, VolumeReady: true, IDEReady: true, SSHReady: true}
	require.NoError(t, repo.FinishWorkspaceRuntime(ctx, claim, ready, "", now))
	w, err = repo.FindWorkspace(ctx, w.ID)
	require.NoError(t, err)
	_, err = repo.UpdateWorkspaceNote(ctx, w.ID, w.Version, "keep unfinished work", now)
	require.NoError(t, err)
	for _, action := range []workspace.Action{workspace.ActionPause, workspace.ActionResume, workspace.ActionRecycle} {
		w, err = repo.FindWorkspace(ctx, w.ID)
		require.NoError(t, err)
		queueRuntimeTestAction(t, repo, w, action)
		queued, err := repo.FindWorkspace(ctx, w.ID)
		require.NoError(t, err)
		require.NotEmpty(t, queued.Runtime.AccessGeneration)
		require.NotEqual(t, w.Runtime.AccessGeneration, queued.Runtime.AccessGeneration)
		// Accepted cleanup must still work after the owner is disabled.
		ownerStatus := identity.UserStatusDisabled
		if action == workspace.ActionResume {
			ownerStatus = identity.UserStatusActive
		}
		require.NoError(t, repo.db.Model(&userRow{}).Where("id = ?", w.OwnerUserID.String()).Update("status", ownerStatus).Error)
		require.NoError(t, (workspaceruntime.Worker{Store: repo, Provider: lifecycleTestProvider{t: t, action: action}}).RunOnce(ctx))
		current, err := repo.FindWorkspace(ctx, w.ID)
		require.NoError(t, err)
		require.Equal(t, action.CompletedStatus(), current.Status)
		require.Equal(t, queued.Runtime.AccessGeneration, current.Runtime.AccessGeneration)
		require.Equal(t, "same-volume", current.Runtime.VolumeName)
		require.Equal(t, w.ImageReference, current.ImageReference)
		require.Equal(t, "keep unfinished work", current.Note)
		if action != workspace.ActionRecycle {
			require.Equal(t, "same-instance", current.Runtime.InstanceID)
		}
	}
}

func TestWorkspaceExecutionLockSerializesLeaseTakeoverAndRejectsOldClaim(t *testing.T) {
	repo, _, now := runtimeFixture(t)
	ctx := context.Background()
	first, err := repo.ClaimWorkspaceRuntime(ctx, now, time.Minute)
	require.NoError(t, err)
	entered, release, finished := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		finished <- repo.WithWorkspaceRuntimeLock(ctx, first, func() error { close(entered); <-release; return nil })
	}()
	<-entered
	require.NoError(t, repo.db.Model(&outboxRow{}).Where("id = ?", first.MessageID.String()).Update("lease_until", now.Add(-time.Second)).Error)
	second, err := repo.ClaimWorkspaceRuntime(ctx, time.Now().UTC(), time.Minute)
	require.NoError(t, err)
	secondEntered, secondFinished := make(chan struct{}), make(chan error, 1)
	go func() {
		secondFinished <- repo.WithWorkspaceRuntimeLock(ctx, second, func() error { close(secondEntered); return nil })
	}()
	select {
	case <-secondEntered:
		t.Error("new lease overlapped an earlier external action")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	require.NoError(t, <-finished)
	require.NoError(t, <-secondFinished)
	require.ErrorIs(t, repo.WithWorkspaceRuntimeLock(ctx, first, func() error { t.Fatal("stale lease executed after lock acquisition"); return nil }), workspaceruntime.ErrLeaseLost)
}
