package command

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/application"
	"rock/internal/controlplane/artifact"
	"rock/internal/controlplane/authorization"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/delivery"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/projectci"
	"rock/internal/controlplane/repobrowse"
	"rock/internal/controlplane/team"
	"rock/internal/controlplane/verification"
)

func TestProjectCIConfigurationRunPermissionsAndLease(t *testing.T) {
	f, ctx := newEnvironmentFixture(t), context.Background()
	vault := credentialTestVault(t)
	f.service.WithCredentialVault(vault)
	_, err := f.service.CreateProject(ctx, f.owner, "project", CreateProject{TeamID: f.teamID, Slug: "ci", RepositoryURL: "https://example.com/org/ci.git"})
	require.NoError(t, err)
	projects, err := f.repo.ListProjects(ctx, f.teamID)
	require.NoError(t, err)
	p := projects[0]
	platform := systemArgoAdmin(t, f)
	_, err = f.service.ConfigureSystemArgo(ctx, platform, "platform-argo", ConfigureSystemArgo{ServerURL: "https://argo.example.com", Namespace: "ci", Token: "ci-secret", Enabled: true})
	require.NoError(t, err)
	require.NoError(t, persistence.NewProjectCIStore(f.repo, vault).SaveTeamRegistry(ctx, projectci.TeamRegistry{TeamID: f.teamID.String(), RegistryKey: "default", Endpoint: "https://registry.example.com", Namespace: "ci"}, "default", ""))
	config := ConfigureProjectCI{TeamID: f.teamID, ProjectID: p.ID, Template: "build", Enabled: true, Environment: map[string]string{"build-script-relative-path": "container/build.sh"}}
	_, err = f.service.ConfigureProjectCI(ctx, f.admin, "cluster-template", config)
	require.ErrorIs(t, err, ErrInvalidCommand)
	require.NoError(t, f.db.Table("team_workflow_definitions").AutoMigrate(&projectci.WorkflowDefinition{}))
	for _, name := range []string{"build", "build-v2"} {
		require.NoError(t, f.repo.CreateWorkflowDefinition(ctx, projectci.WorkflowDefinition{TeamID: f.teamID.String(), Name: name, Manifest: "spec: {workflowTemplateRef: {name: build}}", Version: 1}))
	}
	config.Template = "team/build"
	publisher := f.member(t, "publisher@example.com", f.teamID, team.RoleRelease)
	_, err = f.service.ConfigureProjectCI(ctx, publisher, "release-config", config)
	require.Error(t, err)
	op, err := f.service.ConfigureProjectCI(ctx, f.owner, "config", config)
	require.NoError(t, err)
	replay, err := f.service.ConfigureProjectCI(ctx, f.owner, "config", config)
	require.NoError(t, err)
	require.Equal(t, op.ID, replay.ID)
	_, err = f.service.ConfigureProjectCI(ctx, f.admin, "stale-config", config)
	require.ErrorIs(t, err, ErrConcurrentModification)
	input := RunProjectCI{TeamID: f.teamID, ProjectID: p.ID, Branch: "main", Commit: strings.Repeat("a", 40), DefinitionVersion: 1}
	require.NoError(t, f.db.Exec("UPDATE project_ci_configs SET template = 'build' WHERE project_id = ?", p.ID.String()).Error)
	_, err = f.service.RunProjectCI(ctx, f.owner, "legacy-run", input)
	require.ErrorIs(t, err, projectci.ErrNotConfigured)
	require.NoError(t, f.db.Exec("UPDATE project_ci_configs SET template = 'team/build' WHERE project_id = ?", p.ID.String()).Error)
	_, err = f.service.RunProjectCI(ctx, f.owner, "unknown-commit", input)
	require.ErrorIs(t, err, projectci.ErrInvalid)
	state := repobrowse.LocalState{Overview: repobrowse.Overview{MainBranch: "main", FetchedAt: f.now}, Histories: map[string]repobrowse.History{"main": {Commits: []repobrowse.Commit{{SHA: input.Commit, Message: "CI input"}}}}}
	require.NoError(t, persistence.NewRepositoryBrowserSource(f.repo, nil).SaveLocal(ctx, p, state))
	viewer := f.member(t, "viewer@example.com", f.teamID, team.RoleViewer)
	_, err = f.service.RunProjectCI(ctx, viewer, "viewer-run", input)
	require.Error(t, err)
	op, err = f.service.RunProjectCI(ctx, publisher, "run", input)
	require.NoError(t, err)
	replay, err = f.service.RunProjectCI(ctx, publisher, "run", input)
	require.NoError(t, err)
	require.Equal(t, op.ID, replay.ID)
	runs, err := f.repo.ListProjectCIRuns(ctx, f.teamID, p.ID)
	require.NoError(t, err)
	require.Len(t, runs, 1)
	require.Equal(t, input.Commit, runs[0].Commit)
	require.Equal(t, "default", runs[0].Configuration.RegistryKey)
	require.Equal(t, 1, runs[0].Configuration.RegistryVersion)
	require.Equal(t, "registry.example.com", runs[0].Configuration.Environment["registry"])
	require.NotEmpty(t, runs[0].Configuration.Environment["registry-namespace"])
	require.Equal(t, projectci.WorkflowName(op.ID), runs[0].WorkflowName)
	config.ExpectedVersion, config.Template = 1, "team/build-v2"
	_, err = f.service.ConfigureProjectCI(ctx, f.admin, "config-v2", config)
	require.NoError(t, err)
	store := persistence.NewProjectCIStore(f.repo, vault)
	in, err := store.LoadProjectCIInput(ctx, op.ID)
	require.NoError(t, err)
	require.Equal(t, "team/build", in.Run.Configuration.Template, "queued run retains its configuration")
	require.Equal(t, "ci-secret", string(in.Token))
	clear(in.Token)
	now := time.Now().UTC()
	claim, err := f.repo.ClaimProjectCI(ctx, now)
	require.NoError(t, err)
	_, err = f.repo.ClaimProjectCI(ctx, now)
	require.ErrorIs(t, err, projectci.ErrNoWork)
	stale := claim
	stale.Token = uuid.New()
	result := projectci.Result{Status: "running", WorkflowUID: "argo-uid", Steps: []projectci.Step{}}
	require.ErrorIs(t, f.repo.ObserveProjectCI(ctx, stale, result, now, now), projectci.ErrLeaseLost)
	require.NoError(t, f.repo.ObserveProjectCI(ctx, claim, result, now, now))
	config.ExpectedVersion, config.Enabled = 2, false
	_, err = f.service.ConfigureProjectCI(ctx, f.admin, "disable-ci", config)
	require.NoError(t, err)
	in, err = store.LoadProjectCIInput(ctx, op.ID)
	require.NoError(t, err, "disabling new dispatches must preserve observation of existing Workflows")
	clear(in.Token)
	cancel := CancelProjectCI{TeamID: f.teamID, ProjectID: p.ID, RunID: op.ID}
	_, err = f.service.CancelProjectCI(ctx, f.owner, "cancel", cancel)
	require.NoError(t, err)
	run, err := f.repo.FindProjectCIRun(ctx, op.ID)
	require.NoError(t, err)
	require.True(t, run.CancelRequested)
	claim, err = f.repo.ClaimProjectCI(ctx, now.Add(time.Second))
	require.NoError(t, err)
	result.Status = "canceled"
	require.NoError(t, f.repo.ObserveProjectCI(ctx, claim, result, now.Add(time.Second), now.Add(time.Second)))
	_, err = f.service.CancelProjectCI(ctx, f.owner, "terminal-cancel", cancel)
	require.ErrorIs(t, err, ErrConcurrentModification)
	_, err = f.repo.ClaimProjectCI(ctx, now.Add(2*time.Second))
	require.ErrorIs(t, err, projectci.ErrNoWork)
	config.ExpectedVersion, config.Enabled = 3, true
	_, err = f.service.ConfigureProjectCI(ctx, f.admin, "enable-ci", config)
	require.NoError(t, err)
	t.Run("artifact verification", func(t *testing.T) {
		input.DefinitionVersion = 1
		op, err := f.service.RunProjectCI(ctx, f.owner, "publish", input)
		require.NoError(t, err)
		claim, err := f.repo.ClaimProjectCI(ctx, now)
		require.NoError(t, err)
		require.Equal(t, op.ID, claim.RunID)
		output := projectci.Result{Status: "succeeded", ArtifactStatus: projectci.ArtifactCandidate, ArtifactReference: "registry.example.com/" + runs[0].Configuration.Environment["registry-namespace"] + "/app:v1", ArtifactDigest: "sha256:" + strings.Repeat("b", 64)}
		require.NoError(t, f.repo.ObserveProjectCI(ctx, claim, output, now, now))
		check, err := f.repo.ClaimArtifact(ctx, now)
		require.NoError(t, err)
		policy := verification.Policy{TeamID: f.teamID, ProjectID: p.ID, Version: 1, ValidHours: 24, Verifier: "registry.example.com/verify@sha256:" + strings.Repeat("a", 64)}
		f.repo.VerificationPolicies = verification.Policies{p.ID.String(): policy}
		input := VerifyArtifact{TeamID: f.teamID, OriginID: check.OriginID, PolicyVersion: 1}
		_, err = f.service.VerifyArtifact(ctx, f.owner, "pending", input)
		require.ErrorIs(t, err, projectci.ErrConflict)
		require.NoError(t, f.repo.FinishArtifact(ctx, check, artifact.Outcome{Availability: "available"}, now))
		_, err = f.service.VerifyArtifact(ctx, viewer, "viewer", input)
		require.Error(t, err)
		verify, err := f.service.VerifyArtifact(ctx, f.owner, "verify", input)
		require.NoError(t, err)
		replay, err := f.service.VerifyArtifact(ctx, f.owner, "verify", input)
		require.NoError(t, err)
		require.Equal(t, verify.ID, replay.ID)
		input.PolicyVersion = 2
		_, err = f.service.VerifyArtifact(ctx, f.owner, "verify", input)
		require.ErrorIs(t, err, persistence.ErrOperationIdempotencyConflict)
		v, err := f.repo.ClaimVerification(ctx, now)
		require.NoError(t, err)
		require.Equal(t, verify.ID.String(), v.ID)
		require.Contains(t, v.Image, "@"+output.ArtifactDigest)
		_, err = f.repo.ClaimVerification(ctx, now)
		require.ErrorIs(t, err, projectci.ErrNoWork)
		_, err = f.repo.FindVerification(ctx, uuid.New(), verify.ID)
		require.Error(t, err)
		v.Status, v.Step, v.WorkflowUID = "passed", "Succeeded", "verify-uid"
		require.ErrorIs(t, f.repo.FinishVerification(ctx, v, now.Add(time.Minute)), projectci.ErrLeaseLost)
		require.NoError(t, f.repo.FinishVerification(ctx, v, now))
		require.ErrorIs(t, f.repo.FinishVerification(ctx, v, now), projectci.ErrLeaseLost)
		read := func() artifact.Origin {
			origins, err := f.repo.ProjectOrigins(ctx, artifact.Query{TeamID: f.teamID, ProjectID: p.ID, Limit: 20})
			require.NoError(t, err)
			require.Len(t, origins.Origins, 1)
			return origins.Origins[0]
		}
		require.Equal(t, "passed", read().Verification)
		require.Empty(t, read().ReleaseBlocker)
		component := application.Component{ID: uuid.New(), Key: "api", ProjectID: p.ID, Template: application.Template{Version: 1, Port: 8090}}
		draft := SaveApplication{TeamID: f.teamID, Slug: "portal", Name: "Portal", Components: []application.Component{component}}
		_, err = f.service.SaveApplication(ctx, viewer, "viewer-app", draft)
		require.Error(t, err)
		app, err := f.service.SaveApplication(ctx, f.owner, "create-app", draft)
		require.NoError(t, err)
		create := CreateRelease{TeamID: f.teamID, ApplicationID: app.ID, Version: 1, Changes: []application.Selection{{ComponentID: component.ID, OriginID: check.OriginID}}}
		_, err = f.service.CreateRelease(ctx, viewer, "viewer-release", create)
		require.Error(t, err)
		first, err := f.service.CreateRelease(ctx, f.owner, "r1", create)
		require.NoError(t, err)
		again, err := f.service.CreateRelease(ctx, f.owner, "r1", create)
		require.NoError(t, err)
		require.Equal(t, first.ID, again.ID)
		_, err = f.service.CreateRelease(ctx, f.owner, "stale-r1", create)
		require.ErrorIs(t, err, application.ErrConflict)
		r1, err := f.repo.FindRelease(ctx, f.teamID, app.ID, 1)
		require.NoError(t, err)
		require.Equal(t, first.ID, r1.ID)
		require.Equal(t, v.Image, r1.Components[0].Image)
		draft.ApplicationID = app.ID
		draft.ExpectedVersion = 1
		draft.Slug = ""
		draft.Components[0].Template = application.Template{Version: 2, Port: 9000}
		_, err = f.service.SaveApplication(ctx, f.owner, "edit-app", draft)
		require.NoError(t, err)
		create.Version = 2
		create.Baseline = 1
		create.Changes = nil
		_, err = f.service.CreateRelease(ctx, f.owner, "r2", create)
		require.NoError(t, err)
		r2, err := f.repo.FindRelease(ctx, f.teamID, app.ID, 0)
		require.NoError(t, err)
		require.Equal(t, 2, r2.Revision)
		require.Equal(t, 9000, r2.Components[0].Template.Port)
		old, err := f.repo.FindRelease(ctx, f.teamID, app.ID, 1)
		require.NoError(t, err)
		require.Equal(t, r1, old)
		t.Run("deployment admission and lease", func(t *testing.T) {
			env := credential.DeliveryEnvironment{ID: uuid.NewString(), TeamID: f.teamID.String(), Name: "QA", Protection: "test"}
			require.NoError(t, f.db.Create(&env).Error)
			target := credential.DeploymentTarget{ID: uuid.NewString(), TeamID: env.TeamID, EnvironmentID: env.ID, Kind: "kubernetes", Name: "qa", KubeConfig: credential.KubeConfig{Namespace: "test", Version: 1}}
			require.NoError(t, f.db.Create(&target).Error)
			binding := ConfigureBinding{TeamID: f.teamID, Setup: delivery.Setup{ApplicationID: app.ID, AppVersion: 2, TargetID: uuid.MustParse(target.ID), EnvironmentID: uuid.MustParse(env.ID), TargetVersion: 1, Resources: delivery.Resources{Replicas: 2, CPUMilli: 500, MemoryMi: 512}}}
			b, err := f.service.ConfigureBinding(ctx, f.admin, "qa", binding, delivery.Identity{Namespace: "test", ClusterUID: uuid.New(), NamespaceUID: uuid.New()})
			require.NoError(t, err)
			pr := delivery.PlanRequest{ReleaseID: r2.ID, ConfigVersion: 1}
			plan, err := f.repo.PreviewDeployment(ctx, f.teamID, b.ID, pr, f.now)
			require.NoError(t, err)
			plan.Components[0].Changes = []delivery.Change{{Kind: "Deployment", Action: "create"}, {Kind: "Service", Action: "create"}}
			req := RequestDeployment{TeamID: f.teamID, BindingID: b.ID, Request: delivery.Request{PlanRequest: pr, ExpiresAt: plan.ExpiresAt, PlanHash: delivery.Hash(plan), Reason: "release qa", ExitPlan: "remove test traffic"}}
			_, err = f.service.RequestDeployment(ctx, viewer, "viewer-deploy", req, plan)
			require.ErrorIs(t, err, authorization.ErrTeamDeveloperRequired)
			op, err := f.service.RequestDeployment(ctx, f.owner, "deploy", req, plan)
			require.NoError(t, err)
			replay, err := f.service.RequestDeployment(ctx, f.owner, "deploy", req, delivery.Plan{})
			require.NoError(t, err)
			require.Equal(t, op.ID, replay.ID)
			_, err = f.service.RequestDeployment(ctx, f.admin, "deploy-2", req, plan)
			require.ErrorIs(t, err, delivery.ErrConflict)
			lease, err := f.repo.ClaimDeployment(ctx, f.now)
			require.NoError(t, err)
			require.Equal(t, op.ID, lease.Deployment.ID)
			next := f.now.Add(61 * time.Second)
			fresh, err := f.repo.ClaimDeployment(ctx, next)
			require.NoError(t, err)
			require.NotEqual(t, lease.Token, fresh.Token)
			intent := delivery.Event{Status: "applying", Code: "WRITE_INTENT", Component: "portal-api", Kind: "Deployment"}
			require.ErrorIs(t, f.repo.RecordDeployment(ctx, lease, intent, false, next), projectci.ErrLeaseLost)
			require.NoError(t, f.repo.RecordDeployment(ctx, fresh, intent, false, next))
			require.NoError(t, f.repo.RecordDeployment(ctx, fresh, delivery.Event{Status: "uncertain", Code: "WRITE_NOT_CONFIRMED"}, true, next))
			binding.ExpectedVersion = 1
			binding.BindingID = b.ID
			_, err = f.service.ConfigureBinding(ctx, f.admin, "qa-update", binding, delivery.Identity{Namespace: "test", ClusterUID: plan.Binding.ClusterUID, NamespaceUID: plan.Binding.NamespaceUID})
			require.ErrorIs(t, err, delivery.ErrConflict)
		})
		create.Baseline = 2
		policy.Version++
		f.repo.VerificationPolicies[p.ID.String()] = policy
		require.Equal(t, "POLICY_CHANGED", read().ReleaseBlocker)
		_, err = f.service.CreateRelease(ctx, f.owner, "stale-policy", create)
		require.ErrorIs(t, err, application.ErrUnverified)
		policy.Version--
		f.repo.VerificationPolicies[p.ID.String()] = policy
		require.NoError(t, f.db.Exec("UPDATE team_registries SET version=version+1 WHERE team_id=?", f.teamID.String()).Error)
		require.Equal(t, "ACCESS_CHANGED", read().ReleaseBlocker)
	})
	_, err = f.service.ConfigureSystemArgo(ctx, platform, "disable-platform", ConfigureSystemArgo{ExpectedVersion: 1, ServerURL: "https://argo.example.com", Namespace: "ci", Enabled: false})
	require.NoError(t, err)
	in, err = store.LoadProjectCIInput(ctx, op.ID)
	require.NoError(t, err, "disabled platform must still allow observing an existing Workflow")
	clear(in.Token)
	_, err = f.service.RunProjectCI(ctx, f.owner, "revoked-run", input)
	require.ErrorIs(t, err, projectci.ErrNotConfigured)
}
