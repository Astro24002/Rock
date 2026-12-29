package command

import (
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/projectci"
)

func TestBuildPlanCommandIdentity(t *testing.T) {
	save := SaveBuildPlan{TeamID: uuid.New(), ProjectID: uuid.New(), PlanFields: projectci.PlanFields{Name: "api", Context: "api", Image: "app", Grant: uuid.NewString(), Enabled: true}}
	body, hash, err := payloadAndHash(save)
	require.NoError(t, err)
	require.Contains(t, string(body), "project.ci.plan.save")
	save.Enabled = false
	_, next, err := payloadAndHash(save)
	require.NoError(t, err)
	require.NotEqual(t, hash, next)
	run := RunProjectCI{TeamID: save.TeamID, ProjectID: save.ProjectID, BuildPlan: &projectci.PlanSelection{ID: uuid.New(), Version: 1, SnapshotID: uuid.NewString()}}
	_, first, err := payloadAndHash(run)
	require.NoError(t, err)
	run.BuildPlan.SnapshotID = uuid.NewString()
	_, second, err := payloadAndHash(run)
	require.NoError(t, err)
	require.NotEqual(t, first, second)
}
