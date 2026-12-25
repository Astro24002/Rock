package persistence

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/application"
	"rock/internal/controlplane/artifact"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/outbox"
	"rock/internal/controlplane/projectci"
	"rock/internal/controlplane/team"
	"rock/internal/controlplane/verification"
)

// Real Argo + OCI registry + Rock controllers, with a disposable database.
// Never point this test at a shared or production namespace.
func TestK3sArtifactDelivery(t *testing.T) {
	if os.Getenv("ROCK_K3S_ARTIFACT_SMOKE") != "1" {
		t.Skip("requires the isolated local Argo and TLS Registry")
	}
	argoURL, registryHost := os.Getenv("ROCK_LOCAL_ARGO_URL"), os.Getenv("ROCK_LOCAL_REGISTRY_HOST")
	argoEndpoint, err := url.Parse(argoURL)
	require.NoError(t, err)
	require.Equal(t, "https", argoEndpoint.Scheme)
	require.Equal(t, "2746", argoEndpoint.Port())
	require.Equal(t, "rock-dev-ci", os.Getenv("ROCK_LOCAL_ARGO_NAMESPACE"))
	registryIP, port, err := net.SplitHostPort(registryHost)
	require.NoError(t, err)
	require.Equal(t, "5000", port)
	serviceRange := netip.MustParsePrefix("10.43.0.0/16")
	for _, host := range []string{argoEndpoint.Hostname(), registryIP} {
		ip, err := netip.ParseAddr(host)
		require.NoError(t, err)
		require.True(t, serviceRange.Contains(ip))
	}
	pool, err := x509.SystemCertPool()
	require.NoError(t, err)
	for _, path := range []string{os.Getenv("ROCK_LOCAL_ARGO_CA_FILE"), os.Getenv("ROCK_LOCAL_REGISTRY_CA_FILE")} {
		pem, err := os.ReadFile(path)
		require.NoError(t, err)
		require.True(t, pool.AppendCertsFromPEM(pem))
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	defer transport.CloseIdleConnections()
	client := projectci.NewArgoClient(transport)
	token, err := os.ReadFile(os.Getenv("ROCK_LOCAL_ARGO_TOKEN_FILE"))
	require.NoError(t, err)
	defer clear(token)
	verifier := os.Getenv("ROCK_LOCAL_CI_FIXTURE_IMAGE")
	require.True(t, verification.Pinned(verifier))
	commit := os.Getenv("ROCK_K3S_SMOKE_COMMIT")
	require.True(t, projectci.ValidCommit(commit))

	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Minute)
	defer cancel()
	if config := os.Getenv("ROCK_K3S_JOINT_KUBECONFIG"); config != "" && os.Getenv("ROCK_K3S_DIRECT_SMOKE") == "1" {
		checkLocalDeliveryCluster(t, ctx, config)
	}
	var r *Repository
	var vault *credential.Vault
	if os.Getenv("ROCK_K3S_WEB_SMOKE") == "1" {
		require.NotEmpty(t, os.Getenv("ROCK_D5_DSN"))
		require.NotEmpty(t, os.Getenv("ROCK_K3S_STAGING_NAMESPACE"))
		require.NotEmpty(t, os.Getenv("ROCK_K3S_JOINT_KUBECONFIG"))
		require.Equal(t, "1", os.Getenv("ROCK_K3S_DIRECT_SMOKE"))
		r, vault = drillDB(t)
		var existing int64
		require.NoError(t, r.db.Model(&teamRow{}).Count(&existing).Error)
		require.Zero(t, existing, "requires an empty disposable database")
	} else {
		r = NewRepository(newTestDB(t))
		require.NoError(t, r.db.Table(workflowDefinitions).AutoMigrate(&projectci.WorkflowDefinition{}))
		vault, err = credential.NewVault(credential.Keyring{ActiveKeyID: "smoke", Keys: map[string][]byte{"smoke": bytes.Repeat([]byte{1}, 32)}, IdempotencyKey: bytes.Repeat([]byte{2}, 32)})
		require.NoError(t, err)
	}
	db := r.db
	store := NewProjectCIStore(r, vault)
	// This out-of-cluster drill uses short-lived credentials scoped to its
	// fixtures. The installed server resolves owned namespaces in-cluster.
	store.connection = fixtureConnection(vault)
	teamID := uuid.MustParse(seedTeam(t, db, "rock-ci", team.TeamStatusActive).ID)
	actor := seedUser(t, db, identity.UserStatusActive, "ci-smoke@example.org")
	now := time.Now().UTC()
	membership := seedMembership(t, db, actor.ID, teamID.String(), team.RoleAdmin, team.MembershipStatusActive, now.Add(-time.Minute), nil)
	operator := uuid.MustParse(actor.ID)
	p := artifactProject(t, db, teamID, "R26001")
	p2 := artifactProject(t, db, teamID, "R26002")
	repository := "https://github.com/octocat/Hello-World.git"
	require.NoError(t, db.Model(&projectRow{}).Where("id IN ?", []string{p.ID, p2.ID}).Updates(map[string]any{"repository_url": repository, "default_branch": "master"}).Error)
	projectID := uuid.MustParse(p.ID)
	secondProjectID := uuid.MustParse(p2.ID)
	sealed, err := vault.SealSystemArgo(argoURL, strings.TrimSpace(string(token)))
	require.NoError(t, err)
	require.NoError(t, r.SaveSystemArgoConfig(ctx, projectci.ServerConfig{Version: 1, ServerURL: argoURL, Namespace: "rock-dev-ci", Enabled: true, UpdatedAt: now}, 0, operator, &sealed))
	require.NoError(t, store.SaveTeamRegistry(ctx, projectci.TeamRegistry{TeamID: teamID.String(), RegistryKey: "default", Category: "image", Endpoint: "https://" + registryHost, Namespace: "rock-ci"}, "default", ""))
	manifest, err := os.ReadFile("../../../../dev/k3s/ci-fixture/workflow-template.yaml")
	require.NoError(t, err)
	definition, err := projectci.ParseWorkflowDefinition("rock-delivery-smoke", strings.ReplaceAll(strings.Replace(string(manifest), "kind: WorkflowTemplate", "kind: Workflow", 1), "registry.invalid/ci-fixture:replace", verifier))
	require.NoError(t, err)
	definition.TeamID, definition.Version, definition.CreatedAt = teamID.String(), 1, now
	require.NoError(t, r.CreateWorkflowDefinition(ctx, definition))
	cfg := projectci.Config{TeamID: teamID, ProjectID: projectID, Version: 1, PlatformVersion: 1, ServerURL: argoURL, Namespace: "rock-dev-ci", Template: "team/rock-delivery-smoke", Enabled: true, UpdatedAt: now, RegistryKey: "default"}
	registry, err := store.FindTeamRegistry(ctx, teamID, cfg.RegistryKey)
	require.NoError(t, err)
	namespace, err := r.CIRegistryNamespace(ctx, teamID)
	require.NoError(t, err)
	projectci.ApplyTeamRegistry(&cfg, registry, namespace)
	require.NoError(t, r.SaveProjectCIConfig(ctx, cfg, 0))
	secondConfig := cfg
	secondConfig.ProjectID = secondProjectID
	require.NoError(t, r.SaveProjectCIConfig(ctx, secondConfig, 0))
	input, err := store.SystemArgoInput(ctx)
	require.NoError(t, err)
	require.NoError(t, client.CheckServer(ctx, input))
	clear(input.Token)
	policy := verification.Policy{TeamID: teamID, ProjectID: projectID, Version: 1, Verifier: verifier, ValidHours: 1}
	secondPolicy := policy
	secondPolicy.ProjectID = secondProjectID
	r.VerificationPolicies = verification.Policies{p.ID: policy, p2.ID: secondPolicy}
	ci := projectci.Controller{Store: store, Client: client}
	artifactWorker := artifact.Controller{Store: store, Transport: transport}
	verify := projectci.VerificationController{Store: store, Client: client}

	type scenario struct {
		user, want string
		id, verify uuid.UUID
		projectID  uuid.UUID
		origin     artifact.Origin
	}
	cases := []scenario{
		{user: "1000:1000", want: "passed", projectID: projectID},
		{user: "0:0", want: "failed", projectID: projectID},
		{user: "1000:1000", want: "passed", projectID: secondProjectID},
		{user: "1000:1000", want: "passed", projectID: projectID},
	}
	for i := range cases {
		s := &cases[i]
		op := testOperation(actor.ID, uuid.NewString(), now)
		op.Type, op.ScopeType, op.TeamID = operation.TypeProjectCIRun, operation.ScopeTeam, &teamID
		require.NoError(t, r.CreateOperation(ctx, op))
		s.id = op.ID
		frozen := cfg
		frozen.ProjectID = s.projectID
		require.NoError(t, definition.Bind(&frozen, map[string]string{"image-user": s.user}, true))
		run := projectci.Run{ID: s.id, TeamID: teamID, ProjectID: s.projectID, RequestedBy: operator, Configuration: frozen, RepositoryURL: repository, Branch: "master", Commit: commit, WorkflowName: projectci.WorkflowName(s.id), Result: projectci.Result{Status: "pending"}, CreatedAt: now, UpdatedAt: now}
		require.NoError(t, r.CreateProjectCIRun(ctx, run))
		msg := testOutbox(op.ID, now)
		msg.EventType, msg.AggregateType, msg.AggregateID = outbox.EventProjectCIRequested, outbox.AggregateTypeProjectCI, s.id
		require.NoError(t, r.CreateOutbox(ctx, msg))
		t.Logf("CI %s, expected verification %s", run.WorkflowName, s.want)
	}
	for {
		require.NoError(t, ctx.Err(), "CI observation timed out")
		for range cases {
			if err := ci.Once(ctx); err != nil {
				require.ErrorIs(t, err, projectci.ErrNoWork)
			}
		}
		finished := 0
		for i := range cases {
			s := &cases[i]
			run, err := r.FindProjectCIRun(ctx, s.id)
			require.NoError(t, err)
			if run.Terminal() {
				require.Equal(t, "succeeded", run.Result.Status, "CI %s: %s %s", run.WorkflowName, run.Result.ErrorCode, run.Result.ErrorMessage)
				require.Equal(t, projectci.ArtifactCandidate, run.Result.ArtifactStatus, "artifact: %s", run.Result.ArtifactErrorCode)
				finished++
			}
		}
		if finished == len(cases) {
			break
		}
		time.Sleep(2 * time.Second)
	}

	for range cases {
		require.NoError(t, artifactWorker.Once(ctx))
	}
	for i := range cases {
		s := &cases[i]
		page, err := r.ProjectOrigins(ctx, artifact.Query{TeamID: teamID, ProjectID: s.projectID, RunID: s.id, Limit: 10})
		require.NoError(t, err)
		require.Len(t, page.Origins, 1)
		s.origin = page.Origins[0]
		require.Equal(t, "available", s.origin.Availability, s.origin.Reason)
		require.Equal(t, commit, s.origin.CommitSHA)
		op := testOperation(actor.ID, uuid.NewString(), time.Now().UTC())
		op.Type, op.ScopeType, op.TeamID = operation.TypeArtifactVerify, operation.ScopeTeam, &teamID
		s.verify = op.ID
		_, err = r.RunCommand(ctx, op, func(CommandStore) error { return nil }, func(tx CommandStore) error {
			check := tx.(*Repository)
			if err := check.QueueVerification(ctx, op.ID, teamID, uuid.MustParse(s.origin.ID), operator, uuid.MustParse(membership.ID), policy.Version, time.Now().UTC()); err != nil {
				return err
			}
			return check.UpdateOperationStatus(ctx, op.ID, operation.StatusSucceeded, "", time.Now().UTC())
		})
		require.NoError(t, err)
	}
	for {
		require.NoError(t, ctx.Err(), "verification observation timed out")
		for range cases {
			if err := verify.Once(ctx); err != nil {
				require.ErrorIs(t, err, projectci.ErrNoWork)
			}
		}
		finished := 0
		for _, s := range cases {
			v, err := r.FindVerification(ctx, teamID, s.verify)
			require.NoError(t, err)
			if v.Status != "pending" && v.Status != "running" {
				require.Equal(t, s.want, v.Status, "verification %s: %s", v.WorkflowName, v.Reason)
				require.NotEmpty(t, v.WorkflowUID)
				finished++
			}
		}
		if finished == len(cases) {
			break
		}
		time.Sleep(2 * time.Second)
	}
	for _, s := range cases {
		v, err := r.FindVerification(ctx, teamID, s.verify)
		require.NoError(t, err)
		detail, err := r.ArtifactDetail(ctx, artifact.Query{TeamID: teamID, ArtifactID: uuid.MustParse(s.origin.ArtifactID), RunID: s.id, Limit: 10})
		require.NoError(t, err)
		require.Len(t, detail.Origins, 1)
		require.Equal(t, s.want, detail.Origins[0].Verification)
		if s.want == "passed" {
			require.Empty(t, detail.Origins[0].ReleaseBlocker)
			require.NotNil(t, v.ExpiresAt)
		} else {
			require.NotEmpty(t, detail.Origins[0].ReleaseBlocker)
		}
		t.Logf("%s, image=%s, workflow=%s, UID=%s, status=%s, step=%s, reason=%s", s.user, v.Image, v.WorkflowName, v.WorkflowUID, v.Status, v.Step, v.Reason)
	}
	// Freeze two actual verified project outputs, then replace only one component.
	first, second := uuid.New(), uuid.New()
	app := application.Application{ID: uuid.New(), TeamID: teamID, Name: "CI smoke", Slug: "rock-drill-" + uuid.NewString()[:8], Version: 1, CreatedAt: now, Components: []application.Component{
		{ID: first, ProjectID: projectID, Key: "frontend", Template: application.Template{Version: 1, Port: 8080}},
		{ID: second, ProjectID: secondProjectID, Key: "backend", Template: application.Template{Version: 1, Port: 8080}, DependsOn: []uuid.UUID{first}},
	}}
	submit := func(id uuid.UUID, kind operation.Type, fn func(*Repository) error) error {
		op := testOperation(actor.ID, uuid.NewString(), time.Now().UTC())
		op.ID, op.Type, op.ScopeType, op.TeamID = id, kind, operation.ScopeTeam, &teamID
		_, err := r.RunCommand(ctx, op, func(CommandStore) error { return nil }, func(tx CommandStore) error {
			if err := fn(tx.(*Repository)); err != nil {
				return err
			}
			return tx.UpdateOperationStatus(ctx, id, operation.StatusSucceeded, "", time.Now().UTC())
		})
		return err
	}
	require.NoError(t, submit(app.ID, operation.TypeApplicationSave, func(tx *Repository) error { return tx.SaveApplication(ctx, app.ID, app) }))
	selection := func(component uuid.UUID, s scenario) application.Selection {
		return application.Selection{ComponentID: component, OriginID: uuid.MustParse(s.origin.ID)}
	}
	create := func(baseline int, changes ...application.Selection) error {
		id := uuid.New()
		return submit(id, operation.TypeReleaseCreate, func(tx *Repository) error {
			return tx.CreateRelease(ctx, id, teamID, app.ID, operator, 1, baseline, changes, time.Now().UTC())
		})
	}
	require.ErrorIs(t, create(0, selection(first, cases[1]), selection(second, cases[2])), application.ErrUnverified)
	require.NoError(t, create(0, selection(first, cases[0]), selection(second, cases[2])))
	r1, err := r.FindRelease(ctx, teamID, app.ID, 1)
	require.NoError(t, err)
	browser := newDeliveryBrowser(t, ctx, store, teamID, operator)
	if browser != nil {
		browser("assemble", uuid.Nil)
	} else {
		require.NoError(t, create(1, selection(first, cases[3])))
	}
	r2, err := r.FindRelease(ctx, teamID, app.ID, 2)
	require.NoError(t, err)
	require.Equal(t, cases[3].origin.ID, r2.Components[0].OriginID.String())
	diff, err := r2.Changed(r1)
	require.NoError(t, err)
	require.Equal(t, []uuid.UUID{first}, diff)
	require.NotEqual(t, r1.ContentHash, r2.ContentHash)
	require.Equal(t, r1.Components[1], r2.Components[1])
	require.NotEqual(t, r1.Components[0].Image, r2.Components[0].Image)
	require.ErrorIs(t, create(1, selection(first, cases[0])), application.ErrConflict)
	t.Logf("release R1=%s R2=%s, unchanged component=%s", r1.ContentHash, r2.ContentHash, second)
	if os.Getenv("ROCK_K3S_DIRECT_SMOKE") == "1" {
		exerciseK3sDirect(t, ctx, store, verify, verifier, app, r1, r2, teamID, operator, uuid.MustParse(membership.ID), submit, browser)
	}
	policy.Version++
	r.VerificationPolicies[p.ID] = policy
	passed := cases[0]
	detail, err := r.ArtifactDetail(ctx, artifact.Query{TeamID: teamID, ArtifactID: uuid.MustParse(passed.origin.ArtifactID), RunID: passed.id, Limit: 10})
	require.NoError(t, err)
	require.NotEmpty(t, detail.Origins[0].ReleaseBlocker, "changed policy must invalidate old evidence")
	app.Version, app.Archived = 2, true
	archive := uuid.New()
	require.NoError(t, submit(archive, operation.TypeApplicationSave, func(tx *Repository) error { return tx.SaveApplication(ctx, archive, app) }))
	for _, original := range []application.Release{r1, r2} {
		retained, err := r.FindRelease(ctx, teamID, app.ID, original.Revision)
		require.NoError(t, err)
		require.Equal(t, original, retained)
	}
	// Historical workflows remain visible until their own TTL, while Rock retains the evidence.
}
