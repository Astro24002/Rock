package persistence

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/projectci"
	"rock/internal/controlplane/team"
)

func TestNativeCILeaseRecoveryAndCancel(t *testing.T) {
	ctx, db := t.Context(), newTestDB(t)
	teamID := uuid.MustParse(seedTeam(t, db, "ci-recovery", team.TeamStatusActive).ID)
	claim, _ := artifactRun(t, db, teamID, "R26001")
	store := NewProjectCIStore(NewRepository(db), nil)
	run, err := store.FindProjectCIRun(ctx, claim.RunID)
	require.NoError(t, err)
	run.Configuration.Dockerfile = &projectci.DockerfileBuild{Target: "registry.example/team/api:test"}
	config, err := json.Marshal(run.Configuration)
	require.NoError(t, err)
	require.NoError(t, db.Model(&projectCIRunRow{}).Where("id=?", run.ID.String()).Update("configuration", config).Error)

	now := time.Now().UTC()
	pinned := projectci.Result{Status: "running", WorkflowUID: "original", ContextPending: true}
	require.NoError(t, store.ObserveProjectCI(ctx, claim, pinned, now, now))
	lost, err := store.ClaimProjectCI(ctx, now)
	require.NoError(t, err)
	// Simulate the server stopping before context handoff, then losing its lease.
	restarted := NewProjectCIStore(NewRepository(db), nil)
	later := now.Add(2 * time.Minute)
	recovered, err := restarted.ClaimProjectCI(ctx, later)
	require.NoError(t, err)
	require.Equal(t, lost.RunID, recovered.RunID)
	require.NotEqual(t, lost.Token, recovered.Token)
	require.ErrorIs(t, store.ObserveProjectCI(ctx, lost, projectci.Result{Status: "failed"}, later, later), projectci.ErrLeaseLost)
	input, err := restarted.LoadProjectCIInput(ctx, recovered.RunID)
	require.NoError(t, err)
	require.Equal(t, pinned, input.Run.Result)
	require.True(t, input.CanDispatch(ctx))
	require.NoError(t, restarted.CancelProjectCIRun(ctx, run.ID, later))
	require.False(t, input.CanDispatch(ctx), "an in-flight worker must not deliver credentials after cancellation")
	stop, err := restarted.LoadProjectCIInput(ctx, run.ID)
	require.NoError(t, err)
	require.True(t, stop.Run.CancelRequested)
	require.True(t, stop.CanDispatch(ctx), "the new observation may terminate the original workflow")
	require.NoError(t, restarted.ObserveProjectCI(ctx, recovered, projectci.Result{WorkflowUID: "original", Status: "canceled"}, later, later))
	require.False(t, stop.CanDispatch(ctx))
	_, err = restarted.ClaimProjectCI(ctx, later)
	require.ErrorIs(t, err, projectci.ErrNoWork)
}
