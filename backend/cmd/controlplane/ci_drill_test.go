package main

import (
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/authorization"
	"rock/internal/controlplane/command"
	"rock/internal/controlplane/config"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/objectstore"
	"rock/internal/controlplane/outbox"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/projectci"
	"rock/internal/controlplane/scope"
)

// Operator-only acceptance, never inferred from the first user in a database.
func TestDevQueueDockerfile(t *testing.T) {
	if os.Getenv("ROCK_CI_DRILL") != "queue-rock-dev" || os.Getenv("ROCK_POD_NAMESPACE") != "rock-dev" {
		t.Skip("explicit development acceptance only")
	}
	ctx := t.Context()
	id := uuid.MustParse(os.Getenv("ROCK_CI_PROJECT"))
	team := uuid.MustParse(os.Getenv("DRILL_TEAM"))
	user := uuid.MustParse(os.Getenv("DRILL_ACTOR"))
	cfg, err := config.LoadDatabase()
	require.NoError(t, err)
	db, err := openDatabase(cfg)
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	defer sqlDB.Close()
	repo := persistence.NewRepository(db)
	repo.SnapshotObjects, err = objectstore.Load()
	require.NoError(t, err)
	member, err := repo.FindEffectiveMembership(ctx, user, team, time.Now().UTC())
	require.NoError(t, err)
	actor := command.Actor{UserID: user, Scope: scope.RequestScope{RequestID: "dev-acceptance-" + uuid.NewString(), ActorUserID: user, ScopeType: scope.ScopeTeam, ActiveTeamID: &team, MembershipID: &member.Membership.ID, MembershipRole: &member.Membership.Role}}
	service := command.NewService(repo, authorization.NewService(repo, repo, systemClock{}), systemClock{})
	if os.Getenv("DRILL_BATCH") == "true" {
		vault, err := credential.LoadVault(os.Getenv("ROCK_CREDENTIAL_KEYRING_FILE"))
		require.NoError(t, err)
		store := persistence.NewProjectCIStore(repo, vault)
		p, err := repo.FindProject(ctx, id)
		require.NoError(t, err)
		require.Equal(t, team, p.TeamID)
		plans := []projectci.BatchPlan{{ID: uuid.MustParse(os.Getenv("DRILL_PLAN")), Version: 1}, {ID: uuid.MustParse(os.Getenv("DRILL_SECOND_PLAN")), Version: 1}}
		if os.Getenv("DRILL_PIPELINE") == projectci.ContainerPipeline {
			require.NotEmpty(t, projectci.PipelineDigest())
			for i, sel := range plans {
				rows, err := repo.BuildPlans(ctx, p, sel.ID)
				require.NoError(t, err)
				require.NotEmpty(t, rows)
				old := rows[len(rows)-1]
				require.Equal(t, 1, old.Version)
				require.Equal(t, []string{"app-server", "push-server"}[i], old.Context)
				require.Equal(t, "nano-"+old.Context, old.Image)
				require.Equal(t, os.Getenv("DRILL_GRANT"), old.Grant)
				require.True(t, old.Enabled)
				fields := old.PlanFields
				fields.PipelineTemplate = projectci.ContainerPipeline
				req := command.SaveBuildPlan{TeamID: team, ProjectID: id, PlanID: sel.ID, ExpectedVersion: 1, PlanFields: fields}
				op, err := service.SaveBuildPlan(ctx, actor, "dev-pipeline-v1-"+sel.ID.String(), req)
				require.NoError(t, err)
				plan, err := repo.PlanByOperation(ctx, p, op.ID)
				require.NoError(t, err)
				require.Equal(t, 2, plan.Version)
				require.Equal(t, projectci.PipelineDigest(), plan.PipelineDigest)
				plans[i].Version = plan.Version
			}
		}
		preview, err := store.PreflightBatch(ctx, p, user, uuid.MustParse(os.Getenv("DRILL_SNAPSHOT")), plans)
		require.NoError(t, err)
		require.True(t, store.VerifyBatch(p, user, preview))
		require.False(t, store.VerifyBatch(p, uuid.New(), preview))
		b := preview.Batch
		require.Equal(t, os.Getenv("DRILL_BRANCH"), b.Branch)
		require.Equal(t, os.Getenv("DRILL_COMMIT"), b.Commit)
		for _, item := range b.Items {
			require.Equal(t, os.Getenv("DRILL_TREE"), item.Build.Tree)
		}
		stale := b
		stale.Items = append([]projectci.BatchItem(nil), b.Items...)
		stale.Items[1].RegistryVersion++
		_, err = service.RunBuildBatch(ctx, actor, stale)
		require.ErrorIs(t, err, projectci.ErrConflict)
		_, err = repo.FindProjectCIRun(ctx, b.Items[0].RunID)
		require.ErrorIs(t, err, projectci.ErrNotFound)
		op, err := service.RunBuildBatch(ctx, actor, b)
		require.NoError(t, err)
		again, err := service.RunBuildBatch(ctx, actor, b)
		require.NoError(t, err)
		require.Equal(t, op.ID, again.ID)
		for _, item := range b.Items {
			run, err := repo.FindProjectCIRun(ctx, item.RunID)
			require.NoError(t, err)
			require.Equal(t, b.ID.String(), run.Configuration.Dockerfile.BatchID)
			require.Equal(t, item.Build.Target, run.Configuration.Dockerfile.Target)
			t.Logf("batch=%s run=%s workflow=%s target=%s", b.ID, run.ID, run.WorkflowName, item.Build.Target)
		}
		return
	}
	if os.Getenv("DRILL_PREPARE_PLANS") == "true" {
		vault, err := credential.LoadVault(os.Getenv("ROCK_CREDENTIAL_KEYRING_FILE"))
		require.NoError(t, err)
		store := persistence.NewProjectCIStore(repo, vault)
		p, err := repo.FindProject(ctx, id)
		require.NoError(t, err)
		require.Equal(t, team, p.TeamID)
		var snapshot uuid.UUID
		for _, key := range []string{"DRILL_FIRST_RUN", "DRILL_SECOND_RUN"} {
			original, err := repo.FindProjectCIRun(ctx, uuid.MustParse(os.Getenv(key)))
			require.NoError(t, err)
			require.Equal(t, user, original.RequestedBy)
			require.Equal(t, team, original.TeamID)
			require.Equal(t, id, original.ProjectID)
			require.Equal(t, p.RepositoryURL, original.RepositoryURL)
			require.Equal(t, "succeeded", original.Status)
			build := original.Configuration.Dockerfile
			require.NotNil(t, build)
			source, err := store.ImportGitSnapshot(ctx, p, user, original.Branch, original.Commit, build.Tree)
			require.NoError(t, err)
			if snapshot != uuid.Nil {
				require.Equal(t, snapshot, source.ID)
			}
			snapshot = source.ID
			candidates, err := store.SnapshotCandidates(ctx, p, source.ID)
			require.NoError(t, err)
			found := false
			for _, item := range candidates.Items {
				if item.Context == build.Context {
					found = true
				}
			}
			require.True(t, found)
			req := command.SaveBuildPlan{TeamID: team, ProjectID: id, PlanFields: projectci.PlanFields{Name: build.Context, Image: build.Image, Context: build.Context, Grant: build.Grant, Enabled: true}}
			op, err := service.SaveBuildPlan(ctx, actor, "dev-plan-"+original.ID.String(), req)
			require.NoError(t, err)
			plan, err := repo.PlanByOperation(ctx, p, op.ID)
			require.NoError(t, err)
			sel := projectci.PlanSelection{ID: plan.ID, Version: plan.Version, Tree: source.TreeDigest, SnapshotID: source.ID.String()}
			cfg, err := repo.PlanConfig(ctx, p, uuid.New(), source.Branch, source.Commit, sel)
			require.NoError(t, err)
			original.Configuration = cfg
			data, err := store.BuildSource(ctx, original)
			require.NoError(t, err)
			require.NotEmpty(t, data)
			t.Logf("plan=%s v%d snapshot=%s files=%d compressed=%d", plan.Name, plan.Version, source.ID, source.FileCount, len(data))
			clear(data)
		}
		return
	}
	d := &projectci.DockerfileRequest{Context: os.Getenv("DRILL_DIR"), Image: os.Getenv("DRILL_IMAGE"), Tree: os.Getenv("DRILL_TREE"), Grant: os.Getenv("DRILL_GRANT")}
	in := command.RunProjectCI{TeamID: team, ProjectID: id, Branch: os.Getenv("DRILL_BRANCH"), Commit: os.Getenv("DRILL_COMMIT"), Dockerfile: d}
	if plan := os.Getenv("DRILL_PLAN"); plan != "" {
		version, err := strconv.Atoi(os.Getenv("DRILL_VERSION"))
		require.NoError(t, err)
		in.Dockerfile = nil
		in.BuildPlan = &projectci.PlanSelection{ID: uuid.MustParse(plan), Version: version, Tree: d.Tree, SnapshotID: uuid.MustParse(os.Getenv("DRILL_SNAPSHOT")).String()}
		p, err := repo.FindProject(ctx, id)
		require.NoError(t, err)
		require.Equal(t, team, p.TeamID)
		preview, err := repo.PlanConfig(ctx, p, uuid.New(), in.Branch, in.Commit, *in.BuildPlan)
		require.NoError(t, err)
		require.Equal(t, *d, preview.Dockerfile.DockerfileRequest)
	}
	var runID uuid.UUID
	recheck := os.Getenv("DRILL_RECHECK")
	if recheck != "" {
		runID = uuid.MustParse(recheck)
	} else {
		key := os.Getenv("DRILL_KEY")
		require.NotEmpty(t, key)
		op, err := service.RunProjectCI(ctx, actor, key, in)
		require.NoError(t, err)
		again, err := service.RunProjectCI(ctx, actor, key, in)
		require.NoError(t, err)
		require.Equal(t, op.ID, again.ID)
		runID = op.ID
	}
	run, err := repo.FindProjectCIRun(ctx, runID)
	require.NoError(t, err)
	require.Equal(t, user, run.RequestedBy)
	require.Equal(t, team, run.TeamID)
	require.Equal(t, id, run.ProjectID)
	require.Equal(t, in.Branch, run.Branch)
	require.Equal(t, in.Commit, run.Commit)
	require.NotNil(t, run.Configuration.Dockerfile)
	require.Equal(t, *d, run.Configuration.Dockerfile.DockerfileRequest)
	if in.BuildPlan != nil {
		require.Equal(t, in.BuildPlan.ID.String(), run.Configuration.Dockerfile.PlanID)
		require.Equal(t, in.BuildPlan.SnapshotID, run.Configuration.Dockerfile.SnapshotID)
		require.Equal(t, os.Getenv("ROCK_CI_S3_BUCKET"), run.Configuration.Dockerfile.ContextBucket)
	}
	if recheck != "" {
		require.Equal(t, "succeeded", run.Status)
		require.Equal(t, "candidate", run.ArtifactStatus)
		// Requeue the failed check only. The normal controller must read the
		// digest from the registry again and revalidate its grant under lock.
		res := db.Table("outbox_messages").Where("operation_id=? AND event_type=? AND status=? AND last_error=?", run.ID.String(), outbox.EventArtifactDiscovered, outbox.StatusFailed, "REGISTRY_CHANGED").Updates(map[string]any{"status": outbox.StatusPending, "available_at": time.Now().UTC()})
		require.NoError(t, res.Error)
		require.EqualValues(t, 1, res.RowsAffected)
	}
	t.Logf("dev-acceptance run=%s workflow=%s target=%s", run.ID, run.WorkflowName, run.Configuration.Dockerfile.Target)
}
