package persistence

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/outbox"
	"rock/internal/controlplane/project"
	"rock/internal/controlplane/team"
	"rock/internal/controlplane/workspace"
	"rock/internal/controlplane/workspaceruntime"
)

func runtimeFixture(t *testing.T) (*Repository, workspace.Workspace, time.Time) {
	t.Helper()
	db := newTestDB(t)
	repo := NewRepository(db)
	now := time.Now().UTC()
	u := seedUser(t, db, identity.UserStatusActive, "runtime@example.com")
	target := seedTeam(t, db, "runtime", team.TeamStatusActive)
	seedMembership(t, db, u.ID, target.ID, team.RoleDeveloper, team.MembershipStatusActive, now.Add(-time.Hour), nil)
	p := project.Project{ID: uuid.New(), TeamID: uuid.MustParse(target.ID), Slug: "runtime", Name: "Runtime", RepositoryURL: "https://example.com/rock/runtime.git", DefaultBranch: "main", Status: project.StatusActive, ConfigVersion: 1, CreatedAt: now, UpdatedAt: now}
	require.NoError(t, repo.CreateProject(context.Background(), p))
	w := workspace.Workspace{ID: uuid.New(), TeamID: p.TeamID, ProjectID: p.ID, OwnerUserID: uuid.MustParse(u.ID), Name: "rock-runtime-test", SourceBranch: "main", SourceCommit: strings.Repeat("a", 40), WorkBranch: "work/test", ImageReference: "registry.example.com/dev@sha256:" + strings.Repeat("b", 64), Status: workspace.StatusRequested, Version: 1, CreatedAt: now, UpdatedAt: now}
	require.NoError(t, repo.CreateWorkspace(context.Background(), w))
	op := testOperation(u.ID, "runtime", now)
	op.Type = operation.TypeWorkspaceCreate
	op.Status = operation.StatusSucceeded
	op.TeamID = &w.TeamID
	op.TargetUserID = &w.OwnerUserID
	require.NoError(t, repo.CreateOperation(context.Background(), op))
	event := testOutbox(op.ID, now)
	event.EventType = outbox.EventWorkspaceRequested
	event.AggregateType = outbox.AggregateTypeWorkspace
	event.AggregateID = w.ID
	require.NoError(t, repo.CreateOutbox(context.Background(), event))
	return repo, w, now
}

func TestWorkspaceRuntimeLeaseFencesStaleWorkerAndPreservesNotes(t *testing.T) {
	repo, w, now := runtimeFixture(t)
	ctx := context.Background()
	first, err := repo.ClaimWorkspaceRuntime(ctx, now, time.Minute)
	require.NoError(t, err)
	_, err = repo.ClaimWorkspaceRuntime(ctx, now, time.Minute)
	require.ErrorIs(t, err, workspaceruntime.ErrNoWork)
	input, err := repo.LoadWorkspaceRuntime(ctx, first)
	require.NoError(t, err)
	require.Equal(t, w.ImageReference, input.Configuration.ImageReference)
	staleAt := now.Add(2 * time.Minute)
	require.ErrorIs(t, repo.RenewWorkspaceRuntime(ctx, first, staleAt, time.Minute), workspaceruntime.ErrLeaseLost)
	second, err := repo.ClaimWorkspaceRuntime(ctx, staleAt, time.Minute)
	require.NoError(t, err)
	require.Equal(t, first.MessageID, second.MessageID)
	require.NotEqual(t, first.Token, second.Token)
	require.ErrorIs(t, repo.ObserveWorkspaceRuntime(ctx, first, workspace.Runtime{Phase: "old-worker"}, staleAt), workspaceruntime.ErrLeaseLost)
	require.ErrorIs(t, repo.FinishWorkspaceRuntime(ctx, first, workspace.Runtime{}, "STALE", staleAt), workspaceruntime.ErrLeaseLost)
	current, err := repo.FindWorkspace(ctx, w.ID)
	require.NoError(t, err)
	require.Equal(t, workspace.StatusProvisioning, current.Status)
	_, err = repo.UpdateWorkspaceNote(ctx, w.ID, current.Version, "keep my note", staleAt)
	require.NoError(t, err)
	ready := workspace.Runtime{Backend: "docker", Phase: "ready", VolumeName: "volume", InstanceID: "instance", CodeReady: true, VolumeReady: true, IDEReady: true, SSHReady: true}
	require.NoError(t, repo.FinishWorkspaceRuntime(ctx, second, ready, "", staleAt))
	current, err = repo.FindWorkspace(ctx, w.ID)
	require.NoError(t, err)
	require.Equal(t, workspace.StatusReady, current.Status)
	require.Equal(t, "keep my note", current.Note)
	var row outboxRow
	require.NoError(t, repo.db.First(&row, "id = ?", second.MessageID.String()).Error)
	require.Equal(t, string(outbox.StatusPublished), row.Status)
	require.Nil(t, row.LeaseToken)
	_, err = repo.ClaimWorkspaceRuntime(ctx, staleAt, time.Minute)
	require.ErrorIs(t, err, workspaceruntime.ErrNoWork)
}

func TestWorkspaceRuntimeKeepsAllocatedVolumeIdentity(t *testing.T) {
	repo, w, now := runtimeFixture(t)
	ctx := context.Background()
	claim, err := repo.ClaimWorkspaceRuntime(ctx, now, time.Minute)
	require.NoError(t, err)
	allocated := workspace.Runtime{
		Backend: "kubernetes", Namespace: "development", Phase: "waiting_for_volume",
		VolumeName: "rock-ws-" + w.ID.String(), VolumeUID: "original-claim", NetworkPolicyUID: "original-policy",
	}
	require.NoError(t, repo.ObserveWorkspaceRuntime(ctx, claim, allocated, now))
	for _, change := range []func(*workspace.Runtime){
		func(value *workspace.Runtime) { value.Backend = "docker" },
		func(value *workspace.Runtime) { value.Namespace = "foreign" },
		func(value *workspace.Runtime) { value.VolumeUID = "replacement" },
		func(value *workspace.Runtime) { value.VolumeUID = "" },
		func(value *workspace.Runtime) { value.VolumeName = "replacement" },
		func(value *workspace.Runtime) { value.NetworkPolicyUID = "replacement" },
		func(value *workspace.Runtime) { value.NetworkPolicyUID = "" },
	} {
		value := allocated
		change(&value)
		require.EqualError(t, repo.ObserveWorkspaceRuntime(ctx, claim, value, now), "WORKSPACE_RESOURCE_CONFLICT")
	}
	require.NoError(t, repo.FinishWorkspaceRuntime(ctx, claim, workspace.Runtime{}, "WORKSPACE_VOLUME_REQUEST_FAILED", now))
	stored, err := repo.FindWorkspace(ctx, w.ID)
	require.NoError(t, err)
	require.Equal(t, workspace.StatusFailed, stored.Status)
	require.Equal(t, allocated.VolumeUID, stored.Runtime.VolumeUID)
	require.Equal(t, allocated.VolumeName, stored.Runtime.VolumeName)
	require.Equal(t, allocated.NetworkPolicyUID, stored.Runtime.NetworkPolicyUID)
	require.Equal(t, allocated.Backend, stored.Runtime.Backend)
	require.Equal(t, allocated.Namespace, stored.Runtime.Namespace)
}

type runtimeProviderFunc func(context.Context, workspaceruntime.Input, func(workspace.Runtime) error) (workspace.Runtime, error)

func (f runtimeProviderFunc) Provision(ctx context.Context, in workspaceruntime.Input, observe func(workspace.Runtime) error) (workspace.Runtime, error) {
	return f(ctx, in, observe)
}

func TestWorkspaceWorkerFailureIsRecordedWithoutChangingAcceptedOperation(t *testing.T) {
	repo, w, _ := runtimeFixture(t)
	provider := runtimeProviderFunc(func(ctx context.Context, in workspaceruntime.Input, observe func(workspace.Runtime) error) (workspace.Runtime, error) {
		value := workspace.Runtime{Phase: "pulling_image", Backend: "docker"}
		require.NoError(t, observe(value))
		return value, workspaceruntime.Fail("WORKSPACE_IMAGE_PULL_FAILED")
	})
	require.NoError(t, (workspaceruntime.Worker{Store: repo, Provider: provider}).RunOnce(context.Background()))
	current, err := repo.FindWorkspace(context.Background(), w.ID)
	require.NoError(t, err)
	require.Equal(t, workspace.StatusFailed, current.Status)
	require.Equal(t, "WORKSPACE_IMAGE_PULL_FAILED", current.Runtime.ErrorCode)
	var row outboxRow
	require.NoError(t, repo.db.First(&row, "aggregate_id = ?", w.ID.String()).Error)
	require.Equal(t, string(outbox.StatusFailed), row.Status)
	var op operationRow
	require.NoError(t, repo.db.First(&op, "id = ?", row.OperationID).Error)
	require.Equal(t, string(operation.StatusSucceeded), op.Status)
}

func TestWorkspaceWorkerRejectsIncompleteReadiness(t *testing.T) {
	repo, w, _ := runtimeFixture(t)
	provider := runtimeProviderFunc(func(context.Context, workspaceruntime.Input, func(workspace.Runtime) error) (workspace.Runtime, error) {
		return workspace.Runtime{CodeReady: true, VolumeReady: true, IDEReady: true}, nil
	})
	require.NoError(t, (workspaceruntime.Worker{Store: repo, Provider: provider}).RunOnce(context.Background()))
	current, err := repo.FindWorkspace(context.Background(), w.ID)
	require.NoError(t, err)
	require.Equal(t, workspace.StatusFailed, current.Status)
	require.Equal(t, "WORKSPACE_READINESS_INCOMPLETE", current.Runtime.ErrorCode)
}

func TestWorkspaceWorkerRechecksOwnerBeforeProvisioning(t *testing.T) {
	repo, w, _ := runtimeFixture(t)
	require.NoError(t, repo.db.Model(&userRow{}).Where("id = ?", w.OwnerUserID.String()).Update("status", identity.UserStatusDisabled).Error)
	provider := runtimeProviderFunc(func(context.Context, workspaceruntime.Input, func(workspace.Runtime) error) (workspace.Runtime, error) {
		t.Fatal("provider must not run for disabled owner")
		return workspace.Runtime{}, nil
	})
	require.NoError(t, (workspaceruntime.Worker{Store: repo, Provider: provider}).RunOnce(context.Background()))
	current, err := repo.FindWorkspace(context.Background(), w.ID)
	require.NoError(t, err)
	require.Equal(t, "WORKSPACE_OWNER_NOT_ELIGIBLE", current.Runtime.ErrorCode)
}

func TestWorkspaceWorkerCancellationLeavesEventForLeaseRecovery(t *testing.T) {
	repo, w, now := runtimeFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	provider := runtimeProviderFunc(func(ctx context.Context, in workspaceruntime.Input, observe func(workspace.Runtime) error) (workspace.Runtime, error) {
		require.NoError(t, observe(workspace.Runtime{Phase: "preparing_code"}))
		cancel()
		return workspace.Runtime{}, ctx.Err()
	})
	require.ErrorIs(t, (workspaceruntime.Worker{Store: repo, Provider: provider}).RunOnce(ctx), context.Canceled)
	current, err := repo.FindWorkspace(context.Background(), w.ID)
	require.NoError(t, err)
	require.Equal(t, workspace.StatusProvisioning, current.Status)
	claim, err := repo.ClaimWorkspaceRuntime(context.Background(), now.Add(3*time.Minute), time.Minute)
	require.NoError(t, err)
	require.Equal(t, w.ID, claim.WorkspaceID)
}
