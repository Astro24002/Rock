package persistence

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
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
	"rock/internal/controlplane/verification"
)

func artifactRun(t *testing.T, db *gorm.DB, teamID uuid.UUID, number string) (projectci.Claim, projectci.Result) {
	t.Helper()
	p := artifactProject(t, db, teamID, number)
	return projectBuild(t, db, p, strings.Repeat("a", 40))
}

func artifactProject(t *testing.T, db *gorm.DB, teamID uuid.UUID, number string) projectRow {
	t.Helper()
	p := projectRow{ID: uuid.NewString(), TeamID: teamID.String(), Slug: "app-" + number, Name: "app", RepositoryURL: "https://git.example/" + number, RepositoryHash: []byte(number), DefaultBranch: "main", Status: "active", ProjectNumber: number}
	require.NoError(t, db.Create(&p).Error)
	return p
}

func projectBuild(t *testing.T, db *gorm.DB, p projectRow, commit string) (projectci.Claim, projectci.Result) {
	t.Helper()
	ctx, now := context.Background(), time.Now().UTC().Truncate(time.Microsecond)
	actor := seedUser(t, db, identity.UserStatusActive, uuid.NewString()+"@example.org")
	teamID, number := uuid.MustParse(p.TeamID), p.ProjectNumber
	op := testOperation(actor.ID, uuid.NewString(), now)
	op.Type, op.ScopeType, op.TeamID = operation.TypeProjectCIRun, operation.ScopeTeam, &teamID
	repo := NewRepository(db)
	require.NoError(t, repo.CreateOperation(ctx, op))
	cfg := projectci.Config{TeamID: teamID, ProjectID: uuid.MustParse(p.ID), Template: "team/publish", DefinitionVersion: 1, RegistryKey: "default", RegistryVersion: 1, Environment: map[string]string{"registry": "registry.example:5000", "registry-namespace": "team"}}
	run := projectci.Run{ID: op.ID, TeamID: teamID, ProjectID: cfg.ProjectID, RequestedBy: uuid.MustParse(actor.ID), Configuration: cfg, RepositoryURL: p.RepositoryURL, Branch: "main", Commit: commit, WorkflowName: projectci.WorkflowName(op.ID), Result: projectci.Result{Status: "running"}, CreatedAt: now, UpdatedAt: now}
	require.NoError(t, repo.CreateProjectCIRun(ctx, run))
	msg := testOutbox(op.ID, now)
	msg.EventType, msg.AggregateType, msg.AggregateID = outbox.EventProjectCIRequested, outbox.AggregateTypeProjectCI, op.ID
	require.NoError(t, repo.CreateOutbox(ctx, msg))
	claim, err := repo.ClaimProjectCI(ctx, now)
	require.NoError(t, err)
	require.Equal(t, run.ID, claim.RunID)
	return claim, projectci.Result{Status: "succeeded", ArtifactStatus: projectci.ArtifactCandidate, ArtifactReference: "registry.example:5000/team/app:" + number, ArtifactDigest: "sha256:" + strings.Repeat("a", 64)}
}

func TestArtifactRegistration(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) { exerciseArtifactRegistration(t, newTestDB(t)) })
	t.Run("mariadb", func(t *testing.T) {
		dsn := os.Getenv("ROCK_ARTIFACT_TEST_DSN")
		if dsn == "" {
			t.Skip("requires a disposable migrated MariaDB schema named rock_d1")
		}
		db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
		require.NoError(t, err)
		var name string
		require.NoError(t, db.Raw("SELECT DATABASE()").Scan(&name).Error)
		require.Equal(t, "rock_d1", name)
		exerciseArtifactRegistration(t, db)
	})
}

func TestVerificationMariaDB(t *testing.T) {
	dsn := os.Getenv("ROCK_ARTIFACT_TEST_DSN")
	if dsn == "" {
		t.Skip("requires disposable rock_d1 after TestArtifactRegistration")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	var name string
	require.NoError(t, db.Raw("SELECT DATABASE()").Scan(&name).Error)
	require.Equal(t, "rock_d1", name)
	exerciseVerification(t, db)
}

func TestDeliveryAccessSQLite(t *testing.T) {
	db := newTestDB(t)
	sql, err := db.DB()
	require.NoError(t, err)
	sql.SetMaxOpenConns(1)
	t.Cleanup(func() { sql.Close() })
	tid := uuid.MustParse(seedTeam(t, db, "delivery", team.TeamStatusActive).ID)
	claim, result := artifactRun(t, db, tid, "R26001")
	now := time.Now().UTC()
	require.NoError(t, NewRepository(db).ObserveProjectCI(context.Background(), claim, result, now, now))
	exerciseVerification(t, db)
}

func exerciseVerification(t *testing.T, db *gorm.DB) {
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	r := NewRepository(db)
	claim, err := r.ClaimArtifact(ctx, now)
	require.NoError(t, err)
	var o artifactOriginRow
	require.NoError(t, db.Where("id=?", claim.OriginID.String()).Take(&o).Error)
	actor := seedUser(t, db, identity.UserStatusActive, uuid.NewString()+"@example.org")
	m := seedMembership(t, db, actor.ID, o.TeamID, team.RoleDeveloper, team.MembershipStatusActive, now.Add(-time.Minute), nil)
	require.NoError(t, db.Create(&teamRegistryRow{TeamRegistry: projectci.TeamRegistry{RegistryKey: o.RegistryKey, TeamID: o.TeamID, Version: o.RegistryVersion, Category: "image", Endpoint: "https://" + claim.RegistryHost}}).Error)
	require.NoError(t, db.Create(&systemArgoRow{ID: "argo", ServerURL: "https://argo.example", Namespace: "rock", Version: 1, Enabled: true, UpdatedBy: actor.ID, UpdatedAt: now, KeyID: "fixture", Ciphertext: []byte("fixture")}).Error)
	require.NoError(t, r.FinishArtifact(ctx, claim, artifact.Outcome{Availability: "available"}, now))
	p := verification.Policy{TeamID: claim.TeamID, ProjectID: uuid.MustParse(o.ProjectID), Version: 1, Verifier: "registry.example/team/verify@sha256:" + strings.Repeat("b", 64), ValidHours: 1}
	r.VerificationPolicies = verification.Policies{o.ProjectID: p}
	op := testOperation(actor.ID, uuid.NewString(), now)
	op.Type, op.ScopeType, op.TeamID = operation.TypeArtifactVerify, operation.ScopeTeam, &p.TeamID
	submit := func(fail bool) error {
		copy := op
		copy.ID = uuid.New()
		_, err := r.RunCommand(ctx, copy, func(CommandStore) error { return nil }, func(tx CommandStore) error {
			if err := tx.(*Repository).QueueVerification(ctx, copy.ID, p.TeamID, claim.OriginID, copy.ActorUserID, uuid.MustParse(m.ID), 1, now); err != nil {
				return err
			}
			if fail {
				return projectci.ErrInvalid
			}
			return tx.UpdateOperationStatus(ctx, copy.ID, operation.StatusSucceeded, "", now)
		})
		return err
	}
	require.ErrorIs(t, submit(true), projectci.ErrInvalid)
	_, err = r.ClaimVerification(ctx, now)
	require.ErrorIs(t, err, projectci.ErrNoWork)
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() { results <- submit(false) }()
	}
	require.NoError(t, <-results)
	require.NoError(t, <-results)
	v, err := r.ClaimVerification(ctx, now)
	require.NoError(t, err)
	_, err = r.ClaimVerification(ctx, now)
	require.ErrorIs(t, err, projectci.ErrNoWork)
	v.Status, v.Step, v.WorkflowUID = "passed", "Succeeded", "fixture-uid"
	require.ErrorIs(t, r.FinishVerification(ctx, v, now.Add(time.Minute)), projectci.ErrLeaseLost)
	require.NoError(t, r.FinishVerification(ctx, v, now))
	detail, err := r.ArtifactDetail(ctx, artifact.Query{TeamID: p.TeamID, ArtifactID: uuid.MustParse(o.ArtifactID), ProjectID: p.ProjectID, Limit: 10})
	require.NoError(t, err)
	require.Len(t, detail.Origins, 1)
	require.Equal(t, "passed", detail.Origins[0].Verification)
	require.Empty(t, detail.Origins[0].ReleaseBlocker)
	if db.Migrator().HasTable(&releaseRow{}) {
		exerciseReleaseConcurrency(t, r, p, v, now)
	}
}

func exerciseReleaseConcurrency(t *testing.T, r *Repository, p verification.Policy, v verification.Record, now time.Time) {
	t.Helper()
	ctx := context.Background()
	component := application.Component{ID: uuid.New(), ProjectID: p.ProjectID, Key: "backend", Template: application.Template{Version: 1, Port: 8080}}
	appID := uuid.New()
	submit := func(id uuid.UUID, kind operation.Type, fn func(*Repository) error) error {
		op := testOperation(v.RequestedBy, uuid.NewString(), now)
		op.ID, op.Type, op.TeamID, op.ScopeType = id, kind, &p.TeamID, operation.ScopeTeam
		_, err := r.RunCommand(ctx, op, func(CommandStore) error { return nil }, func(tx CommandStore) error {
			if err := fn(tx.(*Repository)); err != nil {
				return err
			}
			return tx.UpdateOperationStatus(ctx, id, operation.StatusSucceeded, "", now)
		})
		return err
	}
	draft := application.Application{ID: appID, TeamID: p.TeamID, Name: "Portal", Slug: "portal", Version: 1, CreatedAt: now, Components: []application.Component{component}}
	require.NoError(t, submit(appID, operation.TypeApplicationSave, func(tx *Repository) error { return tx.SaveApplication(ctx, appID, draft) }))
	selection := []application.Selection{{ComponentID: component.ID, OriginID: uuid.MustParse(v.OriginID)}}
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			id := uuid.New()
			results <- submit(id, operation.TypeReleaseCreate, func(tx *Repository) error {
				return tx.CreateRelease(ctx, id, p.TeamID, appID, uuid.MustParse(v.RequestedBy), 1, 0, selection, now)
			})
		}()
	}
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	require.NoError(t, first)
	require.ErrorIs(t, second, application.ErrConflict)
	frozen, err := r.FindRelease(ctx, p.TeamID, appID, 1)
	require.NoError(t, err)
	require.Equal(t, v.Image, frozen.Components[0].Image)
	if r.db.Migrator().HasTable(&delivery.Binding{}) {
		env := credential.DeliveryEnvironment{ID: uuid.NewString(), TeamID: p.TeamID.String(), Name: "test", Protection: "test"}
		require.NoError(t, r.db.Create(&env).Error)
		target := credential.DeploymentTarget{ID: uuid.NewString(), TeamID: env.TeamID, EnvironmentID: env.ID, Kind: "kubernetes", Name: "fixture", Ciphertext: []byte{}, KubeConfig: credential.KubeConfig{Endpoint: "https://cluster.example", Namespace: "test", Version: 1}}
		require.NoError(t, r.db.Create(&target).Error)
		setup := delivery.Setup{ApplicationID: appID, AppVersion: 1, TargetID: uuid.MustParse(target.ID), EnvironmentID: uuid.MustParse(env.ID), TargetVersion: 1, Resources: delivery.Resources{Replicas: 1, CPUMilli: 500, MemoryMi: 512}}
		identity := delivery.Identity{ClusterUID: uuid.New(), NamespaceUID: uuid.New(), Namespace: target.Namespace}
		bindingID := uuid.New()
		require.NoError(t, submit(bindingID, operation.TypeBindingConfigure, func(tx *Repository) error {
			return tx.ConfigureBinding(ctx, bindingID, p.TeamID, uuid.Nil, setup, identity, now)
		}))
		setup.ExpectedVersion = 1
		setup.Replicas = 3
		for i := 0; i < 2; i++ {
			go func() {
				id := uuid.New()
				results <- submit(id, operation.TypeBindingConfigure, func(tx *Repository) error {
					return tx.ConfigureBinding(ctx, id, p.TeamID, bindingID, setup, identity, now)
				})
			}()
		}
		a, b := <-results, <-results
		if a != nil {
			a, b = b, a
		}
		require.NoError(t, a)
		require.ErrorIs(t, b, delivery.ErrConflict)
		views, err := r.ListBindings(ctx, p.TeamID, appID)
		require.NoError(t, err)
		require.Len(t, views, 1)
		require.Equal(t, 2, views[0].Version)
		require.Equal(t, setup.Resources, views[0].Config.Resources)
		request := delivery.PlanRequest{ReleaseID: frozen.ID, ConfigVersion: 2}
		preview, err := r.PreviewDeployment(ctx, p.TeamID, bindingID, request, now)
		require.NoError(t, err)
		require.Len(t, preview.Components, 1)
		require.Equal(t, "portal-backend", preview.Components[0].Name)
		require.Equal(t, v.Image, preview.Components[0].Image)
		require.Equal(t, setup.Resources, preview.Resources)
		require.Equal(t, "normal", views[0].AccessLevel)
		require.Equal(t, "normal", preview.AccessLevel)
		if r.db.Migrator().HasTable(&delivery.Deployment{}) {
			preview.Components[0].Changes = []delivery.Change{{Kind: "Deployment", Action: "create"}, {Kind: "Service", Action: "create"}}
			req := delivery.Request{PlanRequest: request, PlanHash: delivery.Hash(preview), ExpiresAt: preview.ExpiresAt, Reason: "test"}
			queue := func(when time.Time) error {
				id := uuid.New()
				return submit(id, operation.TypeDeploymentRequest, func(tx *Repository) error {
					if err := tx.QueueDeployment(ctx, id, p.TeamID, bindingID, uuid.MustParse(v.RequestedBy), uuid.MustParse(v.MembershipID), req, preview, func() time.Time { return when }); err != nil {
						return err
					}
					return tx.CreateOutbox(ctx, outbox.Message{ID: uuid.New(), OperationID: id, AggregateID: id, EventType: outbox.EventDeploymentRequested, AggregateType: outbox.AggregateTypeDeployment, Status: outbox.StatusPending, Payload: []byte(`{}`), CreatedAt: now, UpdatedAt: now, AvailableAt: now})
				})
			}
			require.ErrorIs(t, queue(preview.ExpiresAt), delivery.ErrConflict)
			for i := 0; i < 2; i++ {
				go func() { results <- queue(now) }()
			}
			one, two := <-results, <-results
			if one != nil {
				one, two = two, one
			}
			require.NoError(t, one)
			require.ErrorIs(t, two, delivery.ErrConflict)
			history, err := r.ListDeployments(ctx, p.TeamID, bindingID)
			require.NoError(t, err)
			require.Len(t, history, 1)
			require.Empty(t, history[0].Snapshot)
			d, events, err := r.DeploymentDetail(ctx, p.TeamID, history[0].ID)
			require.NoError(t, err)
			require.Len(t, events, 1)
			require.Equal(t, "queued", d.Status)
			require.NoError(t, r.authorizedDeployment(ctx, d, now))
			stale := d
			stale.MembershipID = uuid.New()
			require.ErrorIs(t, r.authorizedDeployment(ctx, stale, now), delivery.ErrProtected)
			if r.db.Migrator().HasTable(&runtimeRow{}) {
				exerciseRuntimeHistory(t, r, d, now)
				exercisePromotion(t, r, d, now, v.Image)
			}
			require.Equal(t, int64(1), d.Generation)
			require.NotEmpty(t, d.Snapshot)
			_, _, err = r.DeploymentDetail(ctx, uuid.New(), d.ID)
			require.ErrorIs(t, err, gorm.ErrRecordNotFound)
			var n int64
			require.NoError(t, r.db.Model(&outboxRow{}).Where("event_type=?", outbox.EventDeploymentRequested).Count(&n).Error)
			require.Equal(t, int64(1), n)
			request.ExpectedGeneration = 1
		}
		_, err = r.PreviewDeployment(ctx, p.TeamID, bindingID, request, now.Add(time.Duration(v.ValidHours)*time.Hour))
		require.ErrorIs(t, err, application.ErrUnverified)
		request.ExpectedGeneration++
		_, err = r.PreviewDeployment(ctx, p.TeamID, bindingID, request, now)
		require.ErrorIs(t, err, delivery.ErrConflict)
		request.ExpectedGeneration--
		request.ConfigVersion = 1
		_, err = r.PreviewDeployment(ctx, p.TeamID, bindingID, request, now)
		require.ErrorIs(t, err, delivery.ErrConflict)
		store := NewProjectCIStore(r, nil)
		if r.db.Migrator().HasTable(&runtimeRow{}) {
			exerciseRecovery(t, r, p.TeamID, bindingID, setup, identity, submit, now.Add(6*time.Minute))
			exerciseAccessUpgrade(t, r, setup.EnvironmentID, p.TeamID, bindingID, now.Add(7*time.Minute))
		}
		require.ErrorIs(t, store.DeleteTarget(ctx, p.TeamID, setup.TargetID), credential.ErrDeploymentConflict)
		target.Namespace = "other"
		require.ErrorIs(t, store.WriteTarget(ctx, p.TeamID, setup.TargetID, target, ""), credential.ErrDeploymentConflict)
	}
	archiveID := uuid.New()
	draft.Version = 2
	draft.Archived = true
	draft.Components = nil
	require.NoError(t, submit(archiveID, operation.TypeApplicationSave, func(tx *Repository) error { return tx.SaveApplication(ctx, archiveID, draft) }))
	again, err := r.FindRelease(ctx, p.TeamID, appID, 1)
	require.NoError(t, err)
	require.Equal(t, frozen, again)
	_, err = r.FindRelease(ctx, uuid.New(), appID, 1)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
}

func TestArtifactCatalog(t *testing.T) {
	db := newTestDB(t)
	ctx := context.Background()
	repo := NewRepository(db)
	teamID := uuid.MustParse(seedTeam(t, db, "catalog", team.TeamStatusActive).ID)
	reg := teamRegistryRow{TeamRegistry: projectci.TeamRegistry{TeamID: teamID.String(), RegistryKey: "default", Endpoint: "https://registry.example:5000", Category: "image", Version: 1}}
	require.NoError(t, db.Create(&reg).Error)
	var run uuid.UUID
	stamp := time.Now().UTC().Add(time.Second).Truncate(time.Microsecond)
	for i, n := range []string{"R26004", "R26005", "R26006"} {
		c, res := artifactRun(t, db, teamID, n)
		if i == 0 {
			run = c.RunID
		}
		if i == 2 {
			res.ArtifactDigest = "sha256:" + strings.Repeat("b", 64)
		}
		require.NoError(t, repo.ObserveProjectCI(ctx, c, res, stamp, stamp))
	}
	q := artifact.Query{TeamID: teamID, Limit: 1}
	p, err := repo.ListArtifacts(ctx, q)
	require.NoError(t, err)
	require.Len(t, p.Items, 1)
	require.Equal(t, p.Items[0].ID, p.Next)
	q.Cursor = uuid.MustParse(p.Next)
	p2, err := repo.ListArtifacts(ctx, q)
	require.NoError(t, err)
	require.Len(t, p2.Items, 1)
	require.NotEqual(t, p.Items[0].ID, p2.Items[0].ID)
	require.Empty(t, p2.Next)
	q.TeamID = uuid.New()
	_, err = repo.ListArtifacts(ctx, q)
	require.ErrorIs(t, err, projectci.ErrInvalid)
	q.ArtifactID, q.Cursor = q.Cursor, uuid.Nil
	_, err = repo.ArtifactDetail(ctx, q)
	require.ErrorIs(t, err, projectci.ErrNotFound)
	q = artifact.Query{TeamID: teamID, Limit: 1, RunID: run, RegistryKey: "default"}
	p, err = repo.ListArtifacts(ctx, q)
	require.NoError(t, err)
	require.Len(t, p.Items, 1)
	require.Empty(t, p.Next)
	q.ArtifactID = uuid.MustParse(p.Items[0].ID)
	d, err := repo.ArtifactDetail(ctx, q)
	require.NoError(t, err)
	require.Len(t, d.Origins, 1)
	require.Empty(t, d.Next)
	require.Equal(t, run.String(), d.Origins[0].RunID)
	require.Equal(t, strings.Repeat("a", 40), d.Origins[0].CommitSHA)
	projectQuery := artifact.Query{TeamID: teamID, ProjectID: uuid.MustParse(d.Origins[0].ProjectID), RunID: run, Limit: 1}
	config, err := json.Marshal(projectci.Config{Dockerfile: &projectci.DockerfileBuild{
		PlanID: uuid.NewString(), PlanName: "app-server", PlanVersion: 2,
	}})
	require.NoError(t, err)
	require.NoError(t, db.Model(&projectCIRunRow{}).Where("id = ?", run.String()).Update("configuration", config).Error)
	origins, err := repo.ProjectOrigins(ctx, projectQuery)
	require.NoError(t, err)
	require.Len(t, origins.Origins, 1)
	require.Equal(t, "app-server", origins.Origins[0].PlanName)
	require.Equal(t, 2, origins.Origins[0].PlanVersion)
	require.NotEmpty(t, d.Digest)
	require.Equal(t, d.Digest, origins.Origins[0].Digest)
	projectQuery.TeamID = uuid.New()
	origins, err = repo.ProjectOrigins(ctx, projectQuery)
	require.NoError(t, err)
	require.Empty(t, origins.Origins)
	q.RunID = uuid.Nil
	d, err = repo.ArtifactDetail(ctx, q)
	require.NoError(t, err)
	q.Cursor = uuid.MustParse(d.Next)
	d2, err := repo.ArtifactDetail(ctx, q)
	require.NoError(t, err)
	require.Len(t, d2.Origins, 1)
	require.Empty(t, d2.Next)
	require.NotEqual(t, d.Origins[0].ProjectID, d2.Origins[0].ProjectID)
	now := stamp.Add(time.Second)
	available := artifact.Outcome{Availability: "available"}
	for i := 0; i < 3; i++ {
		c, err := repo.ClaimArtifact(ctx, now)
		require.NoError(t, err)
		require.Equal(t, 1, c.Attempt)
		require.Equal(t, teamID, c.TeamID)
		require.Equal(t, "team/app", c.Repository)
		stale := c
		stale.Token = uuid.New()
		require.ErrorIs(t, repo.FinishArtifact(ctx, stale, available, now), projectci.ErrLeaseLost)
		require.ErrorIs(t, repo.FinishArtifact(ctx, c, available, now.Add(2*time.Minute)), projectci.ErrLeaseLost)
		if i == 1 {
			require.NoError(t, db.Model(&reg).Update("version", 2).Error)
		}
		if i == 2 {
			for attempt := 1; attempt <= 4; attempt++ {
				require.Equal(t, attempt, c.Attempt)
				require.NoError(t, repo.FinishArtifact(ctx, c, artifact.Outcome{Availability: "unavailable", Reason: "REGISTRY_ERROR", Retry: true}, now))
				_, err = repo.ClaimArtifact(ctx, now)
				require.ErrorIs(t, err, projectci.ErrNoWork)
				now = now.Add(time.Minute)
				if attempt < 4 {
					c, err = repo.ClaimArtifact(ctx, now)
					require.NoError(t, err)
				}
			}
			break
		}
		require.NoError(t, repo.FinishArtifact(ctx, c, available, now))
		require.ErrorIs(t, repo.FinishArtifact(ctx, c, available, now), projectci.ErrLeaseLost)
	}
	_, err = repo.ClaimArtifact(ctx, now)
	require.ErrorIs(t, err, projectci.ErrNoWork)
	var reasons []string
	require.NoError(t, db.Model(&artifactOriginRow{}).Where("checked_at IS NOT NULL").Pluck("reason", &reasons).Error)
	require.ElementsMatch(t, []string{"", "REGISTRY_CHANGED", "REGISTRY_ERROR"}, reasons)
}

func exerciseArtifactRegistration(t *testing.T, db *gorm.DB) {
	ctx := context.Background()
	teamID := uuid.MustParse(seedTeam(t, db, "ci-"+uuid.NewString(), team.TeamStatusActive).ID)
	repo := NewRepository(db)
	first, result := artifactRun(t, db, teamID, "R26001")
	second, other := artifactRun(t, db, teamID, "R26002")
	now := time.Now().UTC()
	observe := func(c projectci.Claim, r projectci.Result) error { return repo.ObserveProjectCI(ctx, c, r, now, now) }
	stale := first
	stale.Token = uuid.New()
	require.ErrorIs(t, observe(stale, result), projectci.ErrLeaseLost)
	require.ErrorIs(t, repo.ObserveProjectCI(ctx, first, result, now, now.Add(2*time.Minute)), projectci.ErrLeaseLost)
	// Fail after content, provenance and event inserts, before completing the lease.
	broken := result
	broken.ErrorMessage = strings.Repeat("x", 1024*1024)
	require.ErrorIs(t, observe(first, broken), projectci.ErrInvalid)
	var count int64
	require.NoError(t, db.Model(&artifactRow{}).Where("team_id = ?", teamID.String()).Count(&count).Error)
	require.Zero(t, count)
	if db.Dialector.Name() == "mysql" {
		done := make(chan error, 2)
		go func() { done <- observe(first, result) }()
		go func() { done <- observe(second, other) }()
		a, b := <-done, <-done
		require.NoError(t, a)
		require.NoError(t, b)
	} else {
		require.NoError(t, observe(first, result))
		require.NoError(t, observe(second, other))
	}
	require.ErrorIs(t, observe(first, result), projectci.ErrLeaseLost)
	var origins []artifactOriginRow
	require.NoError(t, db.Where("team_id = ?", teamID.String()).Find(&origins).Error)
	require.Len(t, origins, 2)
	require.Equal(t, origins[0].ArtifactID, origins[1].ArtifactID)
	require.NotEqual(t, origins[0].ProjectID, origins[1].ProjectID)
	require.Equal(t, "pending", origins[0].Availability)
	require.NoError(t, db.Model(&outboxRow{}).Where("event_type = ? AND operation_id IN ?", outbox.EventArtifactDiscovered, []string{first.RunID.String(), second.RunID.String()}).Count(&count).Error)
	require.EqualValues(t, 2, count)
	if db.Dialector.Name() == "mysql" {
		foreign := seedTeam(t, db, "other-"+uuid.NewString(), team.TeamStatusActive)
		require.Error(t, db.Model(&artifactOriginRow{}).Where("id = ?", origins[0].ID).Update("team_id", foreign.ID).Error)
	}
	replay := func(r projectci.Result) error {
		require.NoError(t, db.Model(&outboxRow{}).Where("id = ?", first.MessageID.String()).Updates(map[string]any{"status": "processing", "lease_token": first.Token.String(), "lease_until": now.Add(time.Minute)}).Error)
		return observe(first, r)
	}
	require.NoError(t, replay(result))
	changed := result
	changed.ArtifactDigest = "sha256:" + strings.Repeat("c", 64)
	require.ErrorIs(t, replay(changed), projectci.ErrConflict)
	require.NoError(t, replay(result))
	require.NoError(t, db.Model(&artifactRow{}).Where("team_id = ?", teamID.String()).Count(&count).Error)
	require.EqualValues(t, 1, count)
	bad, output := artifactRun(t, db, teamID, "R26003")
	output.ArtifactReference = "registry.example:5000/another/app"
	require.NoError(t, observe(bad, output))
	run, err := repo.FindProjectCIRun(ctx, bad.RunID)
	require.NoError(t, err)
	require.Equal(t, "succeeded", run.Status)
	require.Equal(t, projectci.ArtifactInvalid, run.ArtifactStatus)
	require.Empty(t, run.ArtifactReference)
	require.NoError(t, db.Model(&artifactOriginRow{}).Where("team_id = ?", teamID.String()).Count(&count).Error)
	require.EqualValues(t, 2, count)
}
