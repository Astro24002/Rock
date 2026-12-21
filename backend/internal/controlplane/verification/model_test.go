package verification

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestIndependentPolicies(t *testing.T) {
	id := uuid.New()
	path := filepath.Join(t.TempDir(), "policies.json")
	load := func(entries ...Policy) (Policies, error) {
		raw, err := json.Marshal(entries)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(path, raw, 0600))
		return LoadPolicies(path)
	}
	project := Policy{TeamID: uuid.New(), ProjectID: id, Version: 1, ValidHours: 1, Verifier: "registry.example/trusted/verify@sha256:" + strings.Repeat("a", 64)}
	joint := project
	joint.ProjectID = uuid.Nil
	joint.BindingID = &id
	policies, err := load(project, joint)
	require.NoError(t, err)
	require.Equal(t, project, policies[id.String()])
	require.Equal(t, joint, policies[BindingKey(id)])
	require.NotEqual(t, project.Hash(), joint.Hash())
	now := time.Now()
	expiry := now.Add(time.Hour)
	v := Record{TeamID: project.TeamID.String(), DeploymentID: uuid.NewString(), PolicyHash: joint.Hash(), Status: "passed", Step: "Succeeded", WorkflowUID: "uid", FinishedAt: &now, ExpiresAt: &expiry}
	require.Empty(t, v.JointBlocker(joint, now))
	require.Equal(t, "VERIFICATION_EXPIRED", v.JointBlocker(joint, expiry))
	require.NotEmpty(t, v.Blocker(project, now))
	require.NotEmpty(t, v.Blocker(joint, now))
	_, err = load(joint, joint)
	require.Error(t, err)
	joint.ProjectID = id
	_, err = load(joint)
	require.Error(t, err)
}
