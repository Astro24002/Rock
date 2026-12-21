package persistence

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/delivery"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/outbox"
	"rock/internal/controlplane/team"
)

// SQLite fixtures roll back the staging scenario. The separate MariaDB drill
// commits two competing commands and reconciles the winner over mock HTTPS.
func exerciseStagingPromotion(t *testing.T, r *Repository, source delivery.Deployment, admin, adminMember uuid.UUID, now time.Time, store *drillStore) {
	t.Helper()
	ctx := context.Background()
	db := r.db
	if store == nil {
		db = db.Begin()
		require.NoError(t, db.Error)
		defer db.Rollback()
		r = &Repository{db: db, VerificationPolicies: r.VerificationPolicies}
	}
	cfg := credential.KubeConfig{Endpoint: "https://stage.invalid", Namespace: "stage", Version: 1}
	var cluster *drillCluster
	var live *ProjectCIStore
	if store != nil {
		cluster, cfg = newDrillCluster(t)
		live = store.ProjectCIStore
	}
	d, revMember := queueStagingPromotion(t, ctx, r, source, admin, adminMember, now, live, cfg, "local-drill")
	if store != nil {
		controller := delivery.Controller{Store: store}
		for step := 0; step < 10 && d.Status != "succeeded"; step++ {
			require.NoError(t, controller.Once(ctx))
			var err error
			d, _, err = r.DeploymentDetail(ctx, d.TeamID, d.ID)
			require.NoError(t, err)
			require.NotContains(t, []string{"failed", "uncertain"}, d.Status)
		}
		require.Equal(t, "succeeded", d.Status)
		require.EqualValues(t, 4, cluster.writes.Load())
		observed := store.observe(ctx, d)
		require.Empty(t, observed.Error)
		require.Equal(t, "healthy", observed.Health)
		plan, err := d.FrozenPlan()
		require.NoError(t, err)
		t.Logf("MariaDB: approval=%s deployment=%s competing commands, one winner, four HTTPS fixture writes", plan.Approval.ID, d.ID)
	}
	require.NoError(t, db.Model(&membershipRow{}).Where("id=?", revMember).Update("role", team.RoleDeveloper).Error)
	require.ErrorIs(t, r.authorizedDeployment(ctx, d, now), delivery.ErrConflict)
	t.Log("staging transaction: rollback, replay and revocation verified")
}

// All three fixtures use the same approval, transactional outbox and replay checks.
func queueStagingPromotion(t *testing.T, ctx context.Context, r *Repository, source delivery.Deployment, admin, adminMember uuid.UUID, now time.Time, store *ProjectCIStore, cfg credential.KubeConfig, token string) (delivery.Deployment, uuid.UUID) {
	t.Helper()
	db := r.db
	tid := source.TeamID
	manager := func() (uuid.UUID, uuid.UUID) {
		actor := seedUser(t, db, identity.UserStatusActive, uuid.NewString()+"@example.org")
		m := seedMembership(t, db, actor.ID, tid.String(), team.RoleRelease, team.MembershipStatusActive, now.Add(-time.Minute), nil)
		return uuid.MustParse(actor.ID), uuid.MustParse(m.ID)
	}
	publisher, pubMember := manager()
	reviewer, revMember := manager()
	clock := func() time.Time { return now }
	frozen, err := source.FrozenPlan()
	require.NoError(t, err)
	var config delivery.Config
	require.NoError(t, db.Where("team_id=? AND binding_id=? AND version=?", tid, source.BindingID, source.ConfigVersion).Take(&config).Error)
	env := credential.DeliveryEnvironment{ID: uuid.NewString(), TeamID: tid.String(), Name: "stage", Protection: "staging", AccessLevel: "approval"}
	require.NoError(t, db.Create(&env).Error)
	target := credential.DeploymentTarget{ID: uuid.NewString(), TeamID: env.TeamID, EnvironmentID: env.ID, Kind: "kubernetes", Name: "stage", Ciphertext: []byte{}, KubeConfig: cfg}
	if store != nil {
		require.NoError(t, store.vault.SealTarget(&target, token))
	}
	require.NoError(t, db.Create(&target).Error)
	setup := delivery.Setup{ApplicationID: frozen.Binding.ApplicationID, EnvironmentID: uuid.MustParse(env.ID), TargetID: uuid.MustParse(target.ID), TargetVersion: 1, AppVersion: config.AppVersion, Resources: config.Resources}
	ids := delivery.Identity{ClusterUID: uuid.New(), NamespaceUID: uuid.New(), Namespace: target.Namespace}
	if store != nil {
		ids, err = store.TargetIdentity(ctx, tid, setup)
		require.NoError(t, err)
	}
	op := func(user uuid.UUID, kind operation.Type) operation.Operation {
		o := testOperation(user.String(), uuid.NewString(), now)
		o.Type, o.ScopeType, o.TeamID = kind, operation.ScopeTeam, &tid
		return o
	}
	b := op(admin, operation.TypeBindingConfigure)
	require.NoError(t, submitDeliveryAction(ctx, r, b, func(tx *Repository) error {
		return tx.ConfigureBinding(ctx, b.ID, tid, uuid.Nil, setup, ids, now)
	}))
	approve := func(actor, member uuid.UUID, in delivery.ApprovalAction) uuid.UUID {
		o := op(actor, operation.TypePromotionApproval)
		in.TeamID = tid
		require.NoError(t, submitDeliveryAction(ctx, r, o, func(tx *Repository) error {
			return tx.ApplyApproval(ctx, o.ID, actor, member, in, clock)
		}))
		return o.ID
	}
	approve(admin, adminMember, delivery.ApprovalAction{Action: "policy", SubjectID: setup.EnvironmentID, Publisher: publisher, Reviewer: reviewer})
	to := delivery.PromotionRequest{TargetID: setup.TargetID, TargetVersion: 1, Resources: setup.Resources}
	p, err := r.PreviewPromotion(ctx, tid, source.ID, to, now)
	require.NoError(t, err)
	require.Empty(t, p.Blockers)
	require.NotNil(t, p.Destination)
	require.Equal(t, b.ID, p.Destination.ID)
	aid := approve(publisher, pubMember, delivery.ApprovalAction{Action: "request", SubjectID: source.ID, Target: to, Hash: p.PlanHash, Reason: "release", Recovery: "isolate traffic"})
	read := func() delivery.PromotionApproval {
		var a delivery.PromotionApproval
		require.NoError(t, db.Where("id=?", aid).Take(&a).Error)
		return a
	}
	in := delivery.PlanRequest{ConfigVersion: 1, ReleaseID: source.ReleaseID}
	preview := func(input delivery.PlanRequest) (delivery.Plan, error) {
		return r.PreviewDeployment(ctx, tid, b.ID, input, now)
	}
	_, err = preview(in)
	require.ErrorIs(t, err, delivery.ErrProtected)
	in.ApprovalID = &aid
	_, err = preview(in)
	require.ErrorIs(t, err, delivery.ErrConflict)
	approve(reviewer, revMember, delivery.ApprovalAction{Action: "approve", SubjectID: aid, Reason: "reviewed", Hash: read().Digest()})
	wrong := in
	wrong.ReleaseID = uuid.New()
	_, err = preview(wrong)
	require.ErrorIs(t, err, delivery.ErrConflict)
	wrong = in
	wrong.RestoreFrom = &source.ID
	_, err = preview(wrong)
	require.ErrorIs(t, err, delivery.ErrInvalid)
	plan, err := preview(in)
	require.NoError(t, err)
	require.True(t, plan.ApprovedStaging())
	if store != nil {
		require.NoError(t, store.InspectPlan(ctx, &plan))
		for _, component := range plan.Components {
			require.Len(t, component.Changes, 2)
			for _, change := range component.Changes {
				require.Equal(t, "create", change.Action, "refuse to modify existing staging resources")
			}
		}
	} else {
		for i := range plan.Components {
			plan.Components[i].Changes = []delivery.Change{{Kind: "Deployment", Action: "create"}, {Kind: "Service", Action: "create"}}
		}
	}
	req := delivery.Request{PlanRequest: in, PlanHash: delivery.Hash(plan), ExpiresAt: plan.ExpiresAt, Reason: "release", ExitPlan: "isolate traffic"}
	queue := func(o operation.Operation, member uuid.UUID, input delivery.Request, fail error) error {
		return submitDeliveryAction(ctx, r, o, func(tx *Repository) error {
			if err := tx.QueueDeployment(ctx, o.ID, tid, b.ID, o.ActorUserID, member, input, plan, clock); err != nil {
				return err
			}
			msg := testOutbox(o.ID, now)
			msg.EventType, msg.AggregateType, msg.AggregateID = outbox.EventDeploymentRequested, outbox.AggregateTypeDeployment, o.ID
			if err := tx.CreateOutbox(ctx, msg); err != nil {
				return err
			}
			var linked delivery.PromotionApproval
			if err := tx.db.Where("id=? AND consumed_by=?", aid, o.ID).Take(&linked).Error; err != nil {
				return err
			}
			return fail
		})
	}
	require.ErrorIs(t, queue(op(reviewer, operation.TypeDeploymentRequest), revMember, req, nil), delivery.ErrProtected)
	changed := req
	changed.ExitPlan = "changed"
	require.ErrorIs(t, queue(op(publisher, operation.TypeDeploymentRequest), pubMember, changed, nil), delivery.ErrConflict)
	accepted := op(publisher, operation.TypeDeploymentRequest)
	fault := errors.New("fault after outbox")
	require.ErrorIs(t, queue(accepted, pubMember, req, fault), fault)
	require.Nil(t, read().ConsumedBy)
	var count int64
	require.NoError(t, db.Model(&outboxRow{}).Where("operation_id=?", accepted.ID).Count(&count).Error)
	require.Zero(t, count)
	require.NoError(t, db.Model(&delivery.Deployment{}).Where("binding_id=?", b.ID).Count(&count).Error)
	require.Zero(t, count)
	if db.Dialector.Name() == "sqlite" {
		require.NoError(t, queue(accepted, pubMember, req, nil))
	} else {
		other := op(publisher, operation.TypeDeploymentRequest)
		first := make(chan error, 1)
		go func() { first <- queue(other, pubMember, req, nil) }()
		a, z := queue(accepted, pubMember, req, nil), <-first
		if a != nil {
			a, z, accepted = z, a, other
		}
		require.NoError(t, a)
		require.ErrorIs(t, z, delivery.ErrConflict)
	}
	require.NoError(t, queue(accepted, pubMember, req, fault)) // idempotent replay
	require.ErrorIs(t, queue(op(publisher, operation.TypeDeploymentRequest), pubMember, req, nil), delivery.ErrConflict)
	require.Equal(t, "consumed", r.reviewState(ctx, read(), now))
	_, err = preview(in)
	require.ErrorIs(t, err, delivery.ErrConflict)
	d, events, err := r.DeploymentDetail(ctx, tid, accepted.ID)
	require.NoError(t, err)
	require.Len(t, events, 1)
	require.Equal(t, "PROMOTION_ACCEPTED", events[0].Code)
	require.NoError(t, r.authorizedDeployment(ctx, d, now))
	require.ErrorIs(t, r.authorizedDeployment(ctx, d, read().ExpiresAt), delivery.ErrConflict)
	require.NoError(t, r.observationAccess(ctx, d, plan, read().ExpiresAt))
	return d, revMember
}

// Read the restored records without starting a worker or contacting either target.
func TestStagingRestoreMariaDB(t *testing.T) {
	r, _ := drillDB(t)
	ctx := context.Background()
	var approvals []delivery.PromotionApproval
	require.NoError(t, r.db.Find(&approvals).Error)
	require.Len(t, approvals, 1)
	a := approvals[0]
	require.Equal(t, "approved", a.Status)
	require.NotNil(t, a.ConsumedBy)
	require.Equal(t, "consumed", r.reviewState(ctx, a, a.CreatedAt))
	snapshot, err := approvalSnapshot(a)
	require.NoError(t, err)
	require.NotNil(t, snapshot.Destination)
	require.NotEqual(t, a.RequestedBy, *a.DecidedBy)
	source, _, err := r.DeploymentDetail(ctx, a.TeamID, a.DeploymentID)
	require.NoError(t, err)
	from, err := source.FrozenPlan()
	require.NoError(t, err)
	require.Equal(t, 2, from.Revision)
	require.Equal(t, source.PlanHash, snapshot.SourceHash)
	d, events, err := r.DeploymentDetail(ctx, a.TeamID, *a.ConsumedBy)
	require.NoError(t, err)
	p, err := d.FrozenPlan()
	require.NoError(t, err)
	require.True(t, p.ApprovedStaging())
	require.Equal(t, a.ID, p.Approval.ID)
	require.Equal(t, a.Digest(), p.Approval.ReviewHash)
	require.Equal(t, a.RequestedBy, d.ActorID)
	require.Equal(t, *snapshot.Destination, p.Binding)
	require.Equal(t, from.ReleaseID, d.ReleaseID)
	require.Equal(t, from.ReleaseHash, p.ReleaseHash)
	require.Equal(t, "succeeded", d.Status)
	require.NotEmpty(t, events)
	require.Equal(t, "PROMOTION_ACCEPTED", events[0].Code)
	require.Equal(t, "ROLLOUT_READY", events[len(events)-1].Code)
	var messages []outboxRow
	require.NoError(t, r.db.Where("operation_id=? AND aggregate_id=? AND event_type=?", d.ID, d.ID, outbox.EventDeploymentRequested).Find(&messages).Error)
	require.Len(t, messages, 1)
	require.Equal(t, "published", string(messages[0].Status))
	in := delivery.PlanRequest{ReleaseID: d.ReleaseID, ConfigVersion: d.ConfigVersion, ApprovalID: &a.ID}
	_, err = r.PreviewDeployment(ctx, d.TeamID, d.BindingID, in, *a.DecidedAt)
	require.ErrorIs(t, err, delivery.ErrConflict)
	t.Logf("read-only staging restore: approval=%s deployment=%s consumed, terminal outbox, replay denied", a.ID, d.ID)
}
