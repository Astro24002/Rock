package persistence

import (
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/projectci"
	"rock/internal/controlplane/repobrowse"
)

func TestPipelineHistoryFiltersBeforeLimit(t *testing.T) {
	r, p, u := snapshotFixture(t)
	ctx := t.Context()
	plan, batch := uuid.New(), uuid.New()
	first := uuid.New()
	for i := range 52 {
		id := uuid.New()
		d := &projectci.DockerfileBuild{PlanID: uuid.NewString()}
		d.Context = "same-directory"
		if i < 2 {
			d.BatchID = batch.String()
		}
		if i == 0 {
			id, d.PlanID = first, plan.String()
		}
		require.NoError(t, r.CreateProjectCIRun(ctx, projectci.Run{
			ID: id, TeamID: p.TeamID, ProjectID: p.ID, RequestedBy: u, CreatedAt: time.Unix(int64(i+1), 0),
			Configuration: projectci.Config{Dockerfile: d}, Result: projectci.Result{Status: "succeeded"},
		}))
	}
	items, err := r.ListProjectCIRuns(ctx, p.TeamID, p.ID)
	require.NoError(t, err)
	require.Len(t, items, 50)
	items, err = r.FilteredProjectCIRuns(ctx, p.TeamID, p.ID, plan, uuid.Nil)
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Equal(t, first, items[0].ID)
	items, err = r.FilteredProjectCIRuns(ctx, p.TeamID, p.ID, uuid.Nil, batch)
	require.NoError(t, err)
	require.Len(t, items, 2)
	items, err = r.FilteredProjectCIRuns(ctx, uuid.New(), p.ID, uuid.Nil, batch)
	require.NoError(t, err)
	require.Empty(t, items)
}

func TestBatchPreflight(t *testing.T) {
	r, p, u := snapshotFixture(t)
	ctx := t.Context()
	var reg platformRegistry
	reg.Key, reg.Category, reg.Endpoint, reg.Version = "harbor", "image", "https://registry.example", 1
	require.NoError(t, r.db.Create(&reg).Error)
	var grant platformGrant
	grant.ID, grant.TeamID, grant.RegistryKey, grant.Namespace = uuid.NewString(), p.TeamID.String(), reg.Key, "dev"
	require.NoError(t, r.db.Create(&grant).Error)
	vault, err := credential.NewVault(credential.Keyring{ActiveKeyID: "test", Keys: map[string][]byte{"test": []byte(strings.Repeat("x", 32))}, IdempotencyKey: make([]byte, 32)})
	require.NoError(t, err)
	store := NewProjectCIStore(r, vault)
	meta, err := r.EnsureGitSnapshot(ctx, p, "dev", snapshotCommit, "", u, func(w io.Writer) (repobrowse.SourceTree, error) { return snapshotExport(w, "app/Dockerfile") })
	require.NoError(t, err)
	var plans []projectci.BatchPlan
	for _, name := range []string{"api", "worker", "missing"} {
		fields := projectci.PlanFields{Name: name, Image: name, Context: "app", Grant: grant.ID, Enabled: true}
		if name == "missing" {
			fields.Context = name
		}
		id := uuid.New()
		require.NoError(t, r.SaveBuildPlan(ctx, p, uuid.Nil, id, 0, fields, time.Now()))
		plans = append(plans, projectci.BatchPlan{ID: id, Version: 1})
	}
	_, err = store.PreflightBatch(ctx, p, u, meta.ID, []projectci.BatchPlan{plans[0], plans[0]})
	require.ErrorIs(t, err, projectci.ErrInvalid)
	bad, err := store.PreflightBatch(ctx, p, u, meta.ID, plans)
	require.NoError(t, err)
	require.Empty(t, bad.Receipt)
	require.Empty(t, bad.Batch.Items[0].Issue)
	require.Contains(t, bad.Batch.Items[2].Issue, "Dockerfile")
	preview, err := store.PreflightBatch(ctx, p, u, meta.ID, plans[:2])
	require.NoError(t, err)
	data, err := json.Marshal(preview)
	require.NoError(t, err)
	var got BatchPreview
	require.NoError(t, json.Unmarshal(data, &got))
	require.True(t, store.VerifyBatch(p, u, got))
	require.False(t, store.VerifyBatch(p, uuid.New(), got))
	got.Batch.Items[1].Build.Target = "registry.example/dev/other:v2"
	require.False(t, store.VerifyBatch(p, u, got))
	require.NoError(t, r.db.Delete(&grant).Error)
	revoked, err := store.PreflightBatch(ctx, p, u, meta.ID, plans[:2])
	require.NoError(t, err)
	require.Empty(t, revoked.Receipt)
	require.Contains(t, revoked.Batch.Items[1].Issue, "授权")
}

func TestBuildPlanRevisionsAndBinding(t *testing.T) {
	r, p, u := snapshotFixture(t)
	ctx := t.Context()
	var reg platformRegistry
	reg.Key, reg.Category, reg.Endpoint, reg.Version = "harbor", "image", "https://registry.example", 1
	require.NoError(t, r.db.Create(&reg).Error)
	var grant platformGrant
	grant.ID, grant.TeamID, grant.RegistryKey, grant.Namespace = uuid.NewString(), p.TeamID.String(), reg.Key, "dev"
	require.NoError(t, r.db.Create(&grant).Error)
	fields := projectci.PlanFields{Name: "api", Image: "app", Context: "app", Grant: grant.ID, Enabled: true}
	id := uuid.New()
	save := func(plan, op uuid.UUID, ver int) error {
		return r.db.Transaction(func(tx *gorm.DB) error {
			return NewRepository(tx).SaveBuildPlan(ctx, p, plan, op, ver, fields, time.Now())
		})
	}
	require.NoError(t, save(uuid.Nil, id, 0))
	require.ErrorIs(t, save(uuid.Nil, uuid.New(), 0), projectci.ErrPlanChanged)
	fields.Name = "worker"
	other := uuid.New()
	require.NoError(t, save(uuid.Nil, other, 0))
	require.ErrorIs(t, save(id, uuid.New(), 1), projectci.ErrPlanChanged)
	old, err := r.PlanByOperation(ctx, p, id)
	require.NoError(t, err)
	require.Equal(t, "api", old.Name)
	require.NotNil(t, old.CurrentName)
	require.Equal(t, "registry.example/dev/app", old.Target)
	meta, err := r.EnsureGitSnapshot(ctx, p, "dev", snapshotCommit, "", u, func(w io.Writer) (repobrowse.SourceTree, error) { return snapshotExport(w, "app/Dockerfile") })
	require.NoError(t, err)
	store := NewProjectCIStore(r, nil)
	list, err := store.SnapshotCandidates(ctx, p, meta.ID)
	require.NoError(t, err)
	require.Equal(t, "app", list.Items[0].Context)
	sel := projectci.PlanSelection{ID: id, Version: 1, Tree: meta.TreeDigest, SnapshotID: meta.ID.String()}
	run := uuid.New()
	cfg, err := r.PlanConfig(ctx, p, run, "dev", snapshotCommit, sel)
	require.NoError(t, err)
	require.Equal(t, "api", cfg.Dockerfile.PlanName)
	require.Equal(t, meta.ID.String(), cfg.Dockerfile.SnapshotID)
	require.True(t, strings.HasPrefix(cfg.Dockerfile.Target, old.Target+":rock-"))
	_, err = r.PlanConfig(ctx, p, run, "main", snapshotCommit, sel)
	require.Error(t, err)
	bad := sel
	bad.SnapshotID = uuid.NewString()
	_, err = r.PlanConfig(ctx, p, run, "dev", snapshotCommit, bad)
	require.Error(t, err)
	fields.Name = "api"
	fields.Enabled = false
	require.NoError(t, save(id, uuid.New(), 1))
	require.ErrorIs(t, save(id, uuid.New(), 1), projectci.ErrPlanChanged)
	for _, sel.Version = range []int{1, 2} {
		_, err = r.PlanConfig(ctx, p, run, "dev", snapshotCommit, sel)
		require.ErrorIs(t, err, projectci.ErrPlanChanged)
	}
	rows, err := r.BuildPlans(ctx, p, uuid.Nil)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	versions, err := r.BuildPlans(ctx, p, id)
	require.NoError(t, err)
	require.Len(t, versions, 2)
	require.Nil(t, versions[1].CurrentName)
	require.True(t, versions[1].Enabled)
	require.False(t, versions[0].Enabled)
	foreign := p
	foreign.TeamID = uuid.New()
	_, err = r.BuildPlans(ctx, foreign, id)
	require.ErrorIs(t, err, projectci.ErrNotFound)
	require.ErrorIs(t, r.SaveBuildPlan(ctx, foreign, uuid.Nil, uuid.New(), 0, fields, time.Now()), projectci.ErrCredential)
}
