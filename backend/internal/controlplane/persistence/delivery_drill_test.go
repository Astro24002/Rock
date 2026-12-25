package persistence

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"rock/internal/controlplane/application"
	"rock/internal/controlplane/artifact"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/delivery"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/outbox"
	"rock/internal/controlplane/projectci"
	"rock/internal/controlplane/team"
	"rock/internal/controlplane/testkit"
	"rock/internal/controlplane/verification"
)

func drillDB(t *testing.T) (*Repository, *credential.Vault) {
	t.Helper()
	db, vault := testkit.DrillDB(t)
	return NewRepository(db), vault
}

func fixtureConnection(v *credential.Vault) delivery.TargetConnection {
	return func(_ context.Context, target credential.DeploymentTarget) (credential.KubeConfig, []byte, error) {
		token, err := v.TargetToken(target)
		return target.KubeConfig, token, err
	}
}

type drillStore struct {
	*ProjectCIStore
	available map[string]bool
	crash     bool
	stale     delivery.Lease
}

// Skip worker backoff, let the lost lease expire and simulate the rollout deadline
// without changing the stored timestamps or the hashed deployment snapshot.
func (s *drillStore) ClaimDeployment(ctx context.Context, now time.Time) (delivery.Lease, error) {
	at := now.Add(4 * time.Second)
	if s.stale.Token != uuid.Nil {
		at = now.Add(2 * time.Minute)
	}
	l, err := s.Repository.ClaimDeployment(ctx, at)
	if l.Deployment.Status == "observing" {
		l.Deployment.CreatedAt = now.Add(-16 * time.Minute)
	}
	return l, err
}

func (s *drillStore) RecheckImages(_ context.Context, d delivery.Deployment) error {
	p, err := d.FrozenPlan()
	if err != nil {
		return err
	}
	for _, c := range p.Components {
		if !s.available[c.Image] {
			return delivery.ErrConflict
		}
	}
	return nil
}

func (s *drillStore) RecordDeployment(ctx context.Context, l delivery.Lease, e delivery.Event, release bool, now time.Time) error {
	if s.crash && e.Code == "SUBMITTED" {
		s.crash = false
		s.stale = l
		return context.Canceled
	}
	return s.Repository.RecordDeployment(ctx, l, e, release, now)
}

func TestDeliveryDrillMariaDB(t *testing.T) {
	runDeliveryDrill(t, false)
}

func TestStagingDrillMariaDB(t *testing.T) {
	runDeliveryDrill(t, true)
}

func runDeliveryDrill(t *testing.T, staging bool) {
	r, vault := drillDB(t)
	db := r.db
	ctx := context.Background()
	var existing int64
	require.NoError(t, db.Model(&teamRow{}).Count(&existing).Error)
	require.Zero(t, existing, "requires an empty disposable database")
	clock := func() time.Time { return time.Now().UTC().Truncate(time.Microsecond) }
	tid := uuid.MustParse(seedTeam(t, db, "drill", team.TeamStatusActive).ID)
	actor := seedUser(t, db, identity.UserStatusActive, "drill@example.org")
	member := seedMembership(t, db, actor.ID, tid.String(), team.RoleAdmin, team.MembershipStatusActive, clock().Add(-time.Minute), nil)
	user, mid := uuid.MustParse(actor.ID), uuid.MustParse(member.ID)
	require.NoError(t, db.Create(&teamRegistryRow{TeamRegistry: projectci.TeamRegistry{RegistryKey: "default", TeamID: tid.String(), Version: 1, Category: "image", Endpoint: "https://registry.example:5000"}}).Error)
	require.NoError(t, db.Create(&systemArgoRow{ID: "argo", ServerURL: "https://argo.example", Namespace: "rock", Version: 1, Enabled: true, UpdatedBy: actor.ID, UpdatedAt: clock(), KeyID: "fixture", Ciphertext: []byte("fixture")}).Error)
	store := &drillStore{ProjectCIStore: NewProjectCIStore(r, vault), available: map[string]bool{}, crash: true}
	store.connection = fixtureConnection(vault)
	submit := func(id uuid.UUID, kind operation.Type, fn func(*Repository) error) error {
		op := testOperation(actor.ID, uuid.NewString(), clock())
		op.ID, op.Type, op.TeamID, op.ScopeType = id, kind, &tid, operation.ScopeTeam
		_, err := r.RunCommand(ctx, op, func(CommandStore) error { return nil }, func(tx CommandStore) error {
			if err := fn(tx.(*Repository)); err != nil {
				return err
			}
			return tx.UpdateOperationStatus(ctx, id, operation.StatusSucceeded, "", clock())
		})
		return err
	}
	policy := verification.Policy{TeamID: tid, Version: 1, Verifier: "registry.example/team/verify@sha256:" + strings.Repeat("d", 64), ValidHours: 1}
	r.VerificationPolicies = verification.Policies{}
	verify := func() verification.Record {
		v, err := r.ClaimVerification(ctx, clock())
		require.NoError(t, err)
		v.Status, v.Step, v.WorkflowUID = "passed", "Succeeded", uuid.NewString()
		require.NoError(t, r.FinishVerification(ctx, v, clock()))
		return v
	}
	build := func(project projectRow, digit string) uuid.UUID {
		claim, result := projectBuild(t, db, project, strings.Repeat(digit, 40))
		result.ArtifactDigest = "sha256:" + strings.Repeat(digit, 64)
		require.NoError(t, r.ObserveProjectCI(ctx, claim, result, clock(), clock()))
		image, err := r.ClaimArtifact(ctx, clock())
		require.NoError(t, err)
		require.NoError(t, r.FinishArtifact(ctx, image, artifact.Outcome{Availability: "available"}, clock()))
		p := policy
		p.ProjectID = uuid.MustParse(project.ID)
		r.VerificationPolicies[project.ID] = p
		id := uuid.New()
		require.NoError(t, submit(id, operation.TypeArtifactVerify, func(tx *Repository) error {
			return tx.QueueVerification(ctx, id, tid, image.OriginID, user, mid, 1, clock())
		}))
		v := verify()
		require.Equal(t, id.String(), v.ID)
		require.True(t, strings.HasSuffix(v.Image, "@"+result.ArtifactDigest))
		store.available[v.Image] = true
		return image.OriginID
	}
	front, back := artifactProject(t, db, tid, "R26001"), artifactProject(t, db, tid, "R26002")
	f, b := uuid.New(), uuid.New()
	app := application.Application{ID: uuid.New(), TeamID: tid, Name: "Portal", Slug: "portal", Version: 1, CreatedAt: clock(), Components: []application.Component{
		{ID: b, ProjectID: uuid.MustParse(back.ID), Key: "backend", Template: application.Template{Version: 1, Port: 8080}},
		{ID: f, ProjectID: uuid.MustParse(front.ID), Key: "frontend", Template: application.Template{Version: 1, Port: 8081}, DependsOn: []uuid.UUID{b}},
	}}
	require.NoError(t, submit(app.ID, operation.TypeApplicationSave, func(tx *Repository) error { return tx.SaveApplication(ctx, app.ID, app) }))
	release := func(baseline int, changes ...application.Selection) application.Release {
		id := uuid.New()
		require.NoError(t, submit(id, operation.TypeReleaseCreate, func(tx *Repository) error {
			return tx.CreateRelease(ctx, id, tid, app.ID, user, 1, baseline, changes, clock())
		}))
		v, err := r.FindRelease(ctx, tid, app.ID, baseline+1)
		require.NoError(t, err)
		require.Len(t, v.Components, 2)
		return v
	}
	r1 := release(0, application.Selection{ComponentID: f, OriginID: build(front, "a")}, application.Selection{ComponentID: b, OriginID: build(back, "b")})
	cluster, cfg := newDrillCluster(t)
	env := credential.DeliveryEnvironment{ID: uuid.NewString(), TeamID: tid.String(), Name: "qa", Protection: "test"}
	require.NoError(t, db.Create(&env).Error)
	target := credential.DeploymentTarget{ID: uuid.NewString(), TeamID: env.TeamID, EnvironmentID: env.ID, Kind: "kubernetes", Name: "local", KubeConfig: cfg}
	require.NoError(t, vault.SealTarget(&target, "local-drill"))
	require.NoError(t, db.Create(&target).Error)
	setup := delivery.Setup{ApplicationID: app.ID, AppVersion: 1, TargetID: uuid.MustParse(target.ID), EnvironmentID: uuid.MustParse(env.ID), TargetVersion: 1, Resources: delivery.Resources{Replicas: 1, CPUMilli: 500, MemoryMi: 512}}
	ids, err := store.TargetIdentity(ctx, tid, setup)
	require.NoError(t, err)
	binding := uuid.New()
	require.NoError(t, submit(binding, operation.TypeBindingConfigure, func(tx *Repository) error {
		return tx.ConfigureBinding(ctx, binding, tid, uuid.Nil, setup, ids, clock())
	}))
	jointPolicy := policy
	jointPolicy.BindingID = &binding
	r.VerificationPolicies[verification.BindingKey(binding)] = jointPolicy
	controller := delivery.Controller{Store: store}
	deploy := func(in delivery.PlanRequest, want string) delivery.Deployment {
		t.Helper()
		plan, err := r.PreviewDeployment(ctx, tid, binding, in, clock())
		require.NoError(t, err)
		require.NoError(t, store.InspectPlan(ctx, &plan))
		req := delivery.Request{PlanRequest: in, PlanHash: delivery.Hash(plan), ExpiresAt: plan.ExpiresAt, Reason: "local drill", RollbackSafety: "reversible"}
		if in.ExpectedGeneration == 0 {
			req.ExitPlan = "isolate traffic"
		}
		queue := func(id uuid.UUID) error {
			return submit(id, operation.TypeDeploymentRequest, func(tx *Repository) error {
				if err := tx.QueueDeployment(ctx, id, tid, binding, user, mid, req, plan, clock); err != nil {
					return err
				}
				msg := testOutbox(id, clock())
				msg.EventType, msg.AggregateType, msg.AggregateID = outbox.EventDeploymentRequested, outbox.AggregateTypeDeployment, id
				return tx.CreateOutbox(ctx, msg)
			})
		}
		results := make(chan error, 2)
		for i := 0; i < 2; i++ {
			go func() { results <- queue(uuid.New()) }()
		}
		a, z := <-results, <-results
		if a != nil {
			a, z = z, a
		}
		require.NoError(t, a)
		require.ErrorIs(t, z, delivery.ErrConflict)
		history, err := r.ListDeployments(ctx, tid, binding)
		require.NoError(t, err)
		require.Empty(t, history[0].Snapshot)
		require.Equal(t, plan.Maintenance, history[0].Maintenance)
		id := history[0].ID
		for step := 0; step < 10; step++ {
			err = controller.Once(ctx)
			if errors.Is(err, context.Canceled) && store.stale.Token != uuid.Nil {
				require.ErrorIs(t, queue(uuid.New()), delivery.ErrConflict)
				require.NoError(t, controller.Once(ctx))
				require.ErrorIs(t, r.RecordDeployment(ctx, store.stale, delivery.Event{Code: "SUBMITTED", Status: "applying"}, true, clock()), projectci.ErrLeaseLost)
				store.stale = delivery.Lease{}
			} else {
				require.NoError(t, err)
			}
			d, events, err := r.DeploymentDetail(ctx, tid, id)
			require.NoError(t, err)
			if d.Status == "queued" || d.Status == "observing" || d.Status == "applying" {
				continue
			}
			last := events[len(events)-1]
			t.Logf("%s operation=%s generation=%d R%d/C%d %s %s writes=%d", d.UpdatedAt.Format(time.RFC3339Nano), id, d.Generation, plan.Revision, d.ConfigVersion, d.Status, last.Code, cluster.writes.Load())
			require.Equal(t, want, last.Code)
			return d
		}
		t.Fatal("deployment did not converge")
		return delivery.Deployment{}
	}
	sample := func(d delivery.Deployment, want string) delivery.RuntimeState {
		t.Helper()
		state := store.observe(ctx, d)
		at := clock()
		require.NoError(t, r.saveObservation(ctx, d, at, state))
		items, err := r.RuntimeOverview(ctx, tid, binding, at)
		require.NoError(t, err)
		require.Len(t, items, 1)
		got := items[0].Runtime
		require.Equal(t, want, got.Health)
		require.Len(t, got.Components, 2)
		return got
	}
	first := deploy(delivery.PlanRequest{ReleaseID: r1.ID, ConfigVersion: 1}, "ROLLOUT_READY")
	require.False(t, store.crash)
	require.EqualValues(t, 4, cluster.writes.Load())
	sample(first, "healthy")
	r2 := release(1, application.Selection{ComponentID: b, OriginID: build(back, "c")})
	changed, err := r2.Changed(r1)
	require.NoError(t, err)
	require.Equal(t, []uuid.UUID{b}, changed)
	second := deploy(delivery.PlanRequest{ReleaseID: r2.ID, ConfigVersion: 1, ExpectedGeneration: 1}, "ROLLOUT_READY")
	require.EqualValues(t, 5, cluster.writes.Load())
	sample(second, "healthy")
	observations := TelemetryStore{Repository: r, Source: &telemetryProbe{}}
	window, err := observations.QueryTelemetry(ctx, TelemetryRequest{TeamID: tid, BindingID: binding, ActorID: user, MembershipID: mid, Minutes: 15, Logs: true})
	require.NoError(t, err)
	require.Len(t, window.Deployments, 2)
	require.Equal(t, second.ID, window.Deployments[0].ID)
	require.Equal(t, first.ID, window.Deployments[1].ID)
	require.Equal(t, 2, window.Deployments[0].Revision)
	require.NotNil(t, window.Deployments[0].FinishedAt)
	joint := uuid.New()
	require.NoError(t, submit(joint, operation.TypeDeploymentVerify, func(tx *Repository) error {
		return tx.QueueDeploymentVerification(ctx, joint, tid, second.ID, user, mid, 1, clock())
	}))
	proof := verify()
	require.Equal(t, second.ID.String(), proof.DeploymentID)
	for _, c := range r2.Components {
		require.Contains(t, proof.Subject, c.Image)
	}
	if staging {
		exerciseStagingPromotion(t, r, second, user, mid, clock(), store)
		return
	}
	prod := credential.DeliveryEnvironment{ID: uuid.NewString(), TeamID: env.TeamID, Name: "protected", Protection: "production", AccessLevel: "approval"}
	require.NoError(t, db.Create(&prod).Error)
	protected := credential.DeploymentTarget{ID: uuid.NewString(), TeamID: env.TeamID, EnvironmentID: prod.ID, Kind: "kubernetes", Name: "disabled", Ciphertext: []byte{}, KubeConfig: credential.KubeConfig{Endpoint: "https://unreachable.invalid", Namespace: "prod", Version: 1}}
	require.NoError(t, db.Create(&protected).Error)
	promotion := delivery.PromotionRequest{TargetID: uuid.MustParse(protected.ID), TargetVersion: 1, Resources: setup.Resources}
	exerciseApprovals(t, r, second, promotion, user, mid, clock())
	cluster.offline.Store(true)
	sample(second, "unknown")
	cluster.offline.Store(false)
	cluster.drift.Store(true)
	sample(second, "drifted")
	cluster.drift.Store(false)
	sample(second, "healthy")
	check, err := r.DeploymentVerification(ctx, tid, second.ID, clock())
	require.NoError(t, err)
	require.False(t, check.Valid)
	require.EqualValues(t, 5, cluster.writes.Load())
	setup.Replicas, setup.ExpectedVersion = 2, 1
	config := uuid.New()
	require.NoError(t, submit(config, operation.TypeBindingConfigure, func(tx *Repository) error { return tx.ConfigureBinding(ctx, config, tid, binding, setup, ids, clock()) }))
	failed := deploy(delivery.PlanRequest{ReleaseID: r2.ID, ConfigVersion: 2, ExpectedGeneration: 2}, "ROLLOUT_TIMEOUT")
	require.Equal(t, "failed", failed.Status)
	state := sample(failed, "degraded")
	require.Equal(t, 1, state.Components[0].Ready)
	require.Equal(t, 2, state.Components[1].Ready)
	restore := delivery.PlanRequest{ReleaseID: r1.ID, ConfigVersion: 2, ExpectedGeneration: 3}
	_, err = r.PreviewDeployment(ctx, tid, binding, restore, clock())
	require.ErrorIs(t, err, delivery.ErrRecoveryBlocked)
	restore.RestoreFrom = &first.ID
	p, err := r.PreviewDeployment(ctx, tid, binding, restore, clock())
	require.NoError(t, err)
	require.ErrorIs(t, NewProjectCIStore(r, nil).InspectPlan(ctx, &p), delivery.ErrConflict)
	store.available[r1.Components[0].Image] = false
	missing := deploy(restore, "IMAGE_UNAVAILABLE")
	require.Equal(t, "failed", missing.Status)
	require.EqualValues(t, 7, cluster.writes.Load())
	store.available[r1.Components[0].Image] = true
	restore.ExpectedGeneration, restore.ConfigVersion = missing.Generation, missing.ConfigVersion
	recovered := deploy(restore, "ROLLOUT_READY")
	require.EqualValues(t, 9, cluster.writes.Load())
	state = sample(recovered, "healthy")
	for i, c := range state.Components {
		require.Equal(t, r1.Components[i].Image, c.Image)
		require.Len(t, c.Instances, 1)
		require.True(t, strings.HasSuffix(c.Image, "@"+c.Instances[0].Digest))
	}
	// The current successful recovery is a valid baseline. Restart the same
	// release, then scale it without refreshing the template or service.
	restart := delivery.PlanRequest{ReleaseID: r1.ID, ExpectedGeneration: recovered.Generation, ConfigVersion: recovered.ConfigVersion, Maintenance: &delivery.MaintenanceRequest{Action: "restart"}}
	wrong := restart
	wrong.ReleaseID = r2.ID
	_, err = r.PreviewDeployment(ctx, tid, binding, wrong, clock())
	require.ErrorIs(t, err, delivery.ErrConflict)
	oldPod := state.Components[0].Instances[0].UID
	store.crash = true
	restarted := deploy(restart, "ROLLOUT_READY")
	require.Equal(t, recovered.ConfigVersion, restarted.ConfigVersion)
	require.EqualValues(t, 11, cluster.writes.Load())
	state = sample(restarted, "healthy")
	require.NotEqual(t, oldPod, state.Components[0].Instances[0].UID)
	scale := delivery.PlanRequest{ReleaseID: r1.ID, ExpectedGeneration: restarted.Generation, ConfigVersion: restarted.ConfigVersion, Maintenance: &delivery.MaintenanceRequest{Action: "scale", Replicas: 2}}
	blocked, err := r.PreviewDeployment(ctx, tid, binding, scale, clock())
	require.NoError(t, err)
	changeIdentity := func(key string, value string) any {
		cluster.mu.Lock()
		defer cluster.mu.Unlock()
		resource := cluster.resources["/apis/apps/v1/namespaces/test/deployments/portal-backend"]
		meta := resource["metadata"].(map[string]any)
		if key == "template" {
			spec := resource["spec"].(map[string]any)
			meta = spec["template"].(map[string]any)["metadata"].(map[string]any)
			key = "rock.dev/deployment-id"
		}
		if key != "uid" {
			meta = meta["labels"].(map[string]any)
		}
		old := meta[key]
		meta[key] = value
		return old
	}
	for _, key := range []string{"uid", "rock.dev/deployment-id", "template"} {
		old := changeIdentity(key, uuid.NewString())
		require.ErrorIs(t, store.InspectPlan(ctx, &blocked), delivery.ErrConflict)
		changeIdentity(key, old.(string))
	}
	cluster.autoscaled.Store(true)
	require.ErrorIs(t, store.InspectPlan(ctx, &blocked), delivery.ErrReplicaManaged)
	cluster.autoscaled.Store(false)
	require.EqualValues(t, 11, cluster.writes.Load())
	cluster.allowScale.Store(true)
	scaled := deploy(scale, "ROLLOUT_READY")
	require.Equal(t, restarted.ConfigVersion+1, scaled.ConfigVersion)
	require.EqualValues(t, 13, cluster.writes.Load())
	state = sample(scaled, "healthy")
	for i, c := range state.Components {
		require.Equal(t, r1.Components[i].Image, c.Image)
		require.Equal(t, 2, c.Ready)
		require.Equal(t, 2, c.Desired)
	}
	overview, err := r.RuntimeOverview(ctx, tid, binding, clock())
	require.NoError(t, err)
	require.Equal(t, &r1.ID, overview[0].ReleaseID)
	require.Equal(t, "direct", overview[0].Mode)
	// Scale updates the Deployment marker but keeps the preceding Pod template.
	restart.ExpectedGeneration, restart.ConfigVersion = scaled.Generation, scaled.ConfigVersion
	afterScale, err := r.PreviewDeployment(ctx, tid, binding, restart, clock())
	require.NoError(t, err)
	require.NoError(t, store.InspectPlan(ctx, &afterScale))
	savedTemplate := changeIdentity("template", uuid.NewString())
	require.ErrorIs(t, store.InspectPlan(ctx, &afterScale), delivery.ErrConflict)
	changeIdentity("template", savedTemplate.(string))
	// Restore the restart baseline as an ordinary deployment, never as a
	// replay of the old maintenance intent.
	rollback := delivery.PlanRequest{ReleaseID: r1.ID, ExpectedGeneration: scaled.Generation, ConfigVersion: scaled.ConfigVersion, RestoreFrom: &restarted.ID}
	rollbackPlan, err := r.PreviewDeployment(ctx, tid, binding, rollback, clock())
	require.NoError(t, err)
	require.Nil(t, rollbackPlan.Maintenance)
	require.Equal(t, 1, rollbackPlan.Resources.Replicas)
	uid := state.Components[0].Instances[0].UID
	logs, err := store.RuntimeLogs(ctx, tid, binding, uid, user)
	require.NoError(t, err)
	require.Equal(t, "running\n[redacted]", logs)
	logs, err = store.RuntimeLogs(ctx, uuid.New(), binding, uid, user)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	require.Empty(t, logs)
	logs, err = store.RuntimeLogs(ctx, tid, binding, uuid.New(), user)
	require.ErrorIs(t, err, delivery.ErrConflict)
	require.Empty(t, logs)
	require.EqualValues(t, 1, cluster.logReads.Load())
	// Revoke after authorization, while the upstream log response is in flight.
	cluster.mu.Lock()
	cluster.onLog = func() {
		if err := db.Model(&membershipRow{}).Where("id=?", mid).Update("status", "revoked").Error; err != nil {
			t.Error(err)
		}
	}
	cluster.mu.Unlock()
	for i := 0; i < 2; i++ {
		logs, err = store.RuntimeLogs(ctx, tid, binding, uid, user)
		require.ErrorIs(t, err, delivery.ErrProtected)
		require.Empty(t, logs)
	}
	require.EqualValues(t, 2, cluster.logReads.Load())
	require.ErrorIs(t, r.authorizedDeployment(ctx, scaled, clock()), delivery.ErrProtected)
	require.EqualValues(t, 13, cluster.writes.Load())
}

// The original HTTPS server is gone. This half of the drill must be read-only:
// never run a worker or contact a target from a restored database.
func TestDeliveryRestoreMariaDB(t *testing.T) {
	r, vault := drillDB(t)
	ctx := context.Background()
	var binding delivery.Binding
	require.NoError(t, r.db.Take(&binding).Error)
	require.EqualValues(t, 7, binding.Generation)
	var target credential.DeploymentTarget
	require.NoError(t, r.db.Where("team_id=? AND id=?", binding.TeamID, binding.TargetID).Take(&target).Error)
	wrong, err := credential.NewVault(credential.Keyring{ActiveKeyID: "drill", Keys: map[string][]byte{"drill": []byte(strings.Repeat("x", 32))}, IdempotencyKey: make([]byte, 32)})
	require.NoError(t, err)
	_, err = wrong.TargetToken(target)
	require.Error(t, err)
	token, err := vault.TargetToken(target)
	require.NoError(t, err)
	require.True(t, string(token) == "local-drill")
	clear(token)
	var history []delivery.Deployment
	require.NoError(t, r.db.Order("generation").Find(&history).Error)
	require.Len(t, history, 7)
	for i, d := range history {
		plan, err := d.FrozenPlan()
		require.NoError(t, err)
		require.Equal(t, []int{1, 2, 2, 1, 1, 1, 1}[i], plan.Revision)
		require.Equal(t, []int{1, 1, 2, 3, 4, 4, 5}[i], d.ConfigVersion)
		require.Equal(t, []string{"succeeded", "succeeded", "failed", "failed", "succeeded", "succeeded", "succeeded"}[i], d.Status)
		if i == 3 || i == 4 {
			require.Equal(t, &history[0].ID, d.RestoreFrom)
		}
		if i >= 5 {
			require.Equal(t, &delivery.Maintenance{Action: []string{"restart", "scale"}[i-5], BeforeReplicas: 1}, plan.Maintenance)
			require.Equal(t, i-4, plan.Resources.Replicas)
			require.Nil(t, d.RestoreFrom)
		}
		release, err := r.FindRelease(ctx, d.TeamID, binding.ApplicationID, plan.Revision)
		require.NoError(t, err)
		require.Equal(t, plan.ReleaseHash, release.ContentHash)
		require.Len(t, release.Components, 2)
		for j, c := range release.Components {
			var origin artifactOriginRow
			require.NoError(t, r.db.Where("id=? AND team_id=? AND project_id=?", c.OriginID, d.TeamID, c.ProjectID).Take(&origin).Error)
			run, err := r.FindProjectCIRun(ctx, uuid.MustParse(origin.RunID))
			require.NoError(t, err)
			require.Equal(t, run.Commit, origin.CommitSHA)
			require.Len(t, run.Commit, 40)
			require.Equal(t, c.Image, plan.Components[j].Image)
			require.True(t, strings.HasSuffix(c.Image, "@"+run.Result.ArtifactDigest))
		}
		_, events, err := r.DeploymentDetail(ctx, d.TeamID, d.ID)
		require.NoError(t, err)
		require.NotEmpty(t, events)
		if i >= 5 {
			require.Equal(t, []string{"RESTART_ACCEPTED", "SCALE_ACCEPTED"}[i-5], events[0].Code)
		}
		require.Equal(t, d.Status, events[len(events)-1].Status)
	}
	var n int64
	for _, status := range []string{"superseded", "rejected"} {
		require.NoError(t, r.db.Table("promotion_approvals").Where("deployment_id=? AND status=? AND decided_by<>requested_by AND decision_id IS NOT NULL", history[1].ID, status).Count(&n).Error)
		require.EqualValues(t, 1, n)
	}
	require.NoError(t, r.db.Model(&outboxRow{}).Where("event_type=? AND status NOT IN ('published','failed')", outbox.EventDeploymentRequested).Count(&n).Error)
	require.Zero(t, n)
	require.NoError(t, r.db.Model(&logAccess{}).Where("outcome='denied'").Count(&n).Error)
	require.EqualValues(t, 3, n)
	require.NoError(t, r.db.Model(&telemetryLogAccess{}).Where("outcome='ok' AND binding_id=?", history[0].BindingID).Count(&n).Error)
	require.EqualValues(t, 1, n)
	t.Log("read-only restore: 7 hashed snapshots including restart and scale, 2 projects, CI provenance, independent review, log denials, target key and terminal outbox verified")
}
