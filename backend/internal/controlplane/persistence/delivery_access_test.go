package persistence

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/delivery"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/team"
)

func TestEnvironmentProtection(t *testing.T) {
	ctx := context.Background()
	r := NewRepository(newTestDB(t))
	s := NewProjectCIStore(r, nil)
	tid := uuid.New()
	require.ErrorIs(t, s.WriteEnvironment(ctx, tid, uuid.Nil, "qa", "test", "invalid", false), credential.ErrDeploymentInput)
	require.NoError(t, s.WriteEnvironment(ctx, tid, uuid.Nil, "qa", "test", "", false))
	list := func() []credential.DeliveryEnvironment {
		envs, _, err := s.DeliveryCatalogue(ctx, tid)
		require.NoError(t, err)
		return envs
	}
	qa := list()[0]
	require.Equal(t, "normal", qa.AccessLevel)
	id := uuid.MustParse(qa.ID)
	require.NoError(t, s.WriteEnvironment(ctx, tid, id, "qa", "test", "protected", false))
	require.NoError(t, s.WriteEnvironment(ctx, tid, id, "renamed", "", "", false))
	require.Equal(t, "protected", list()[0].AccessLevel)
	require.ErrorIs(t, s.WriteEnvironment(ctx, tid, id, "qa", "development", "normal", false), credential.ErrDeploymentConflict)
	require.Equal(t, "test", list()[0].Protection)
	require.NoError(t, s.WriteEnvironment(ctx, tid, id, "qa", "staging", "approval", false))
	require.ErrorIs(t, s.WriteEnvironment(ctx, tid, id, "qa", "", "protected", false), credential.ErrDeploymentConflict)
	require.False(t, list()[0].AllowDirect())
	_, err := r.ApprovalPolicy(ctx, tid, id)
	require.NoError(t, err)
	require.NoError(t, s.WriteEnvironment(ctx, tid, uuid.Nil, "prod", "production", "normal", false))
	prod := list()[0]
	require.Equal(t, "production", prod.Protection)
	require.Equal(t, "approval", prod.AccessLevel)
	require.False(t, prod.AllowDirect())
	pid := uuid.MustParse(prod.ID)
	require.ErrorIs(t, s.WriteEnvironment(ctx, tid, pid, "prod", "test", "approval", false), credential.ErrDeploymentConflict)
	require.ErrorIs(t, s.WriteEnvironment(ctx, tid, pid, "prod", "", "normal", false), credential.ErrDeploymentConflict)
	require.NoError(t, s.WriteEnvironment(ctx, tid, uuid.Nil, "sandbox", "test", "normal", false))
	require.NoError(t, s.WriteTarget(ctx, tid, uuid.Nil, credential.DeploymentTarget{Kind: "compose", Name: "prod", EnvironmentID: prod.ID}, ""))
	_, targets, err := s.DeliveryCatalogue(ctx, tid)
	require.NoError(t, err)
	require.Empty(t, targets, "legacy Compose targets must not be offered for deployment")
	var target credential.DeploymentTarget
	require.NoError(t, r.db.Where("team_id=? AND kind='compose'", tid).Take(&target).Error)
	target.EnvironmentID = list()[2].ID
	require.ErrorIs(t, s.WriteTarget(ctx, tid, uuid.MustParse(target.ID), target, ""), credential.ErrDeploymentConflict)
}

func exerciseAccessUpgrade(t *testing.T, r *Repository, env, tid, binding uuid.UUID, now time.Time) {
	t.Helper()
	ctx := context.Background()
	s := NewProjectCIStore(r, nil)
	history, err := r.ListDeployments(ctx, tid, binding)
	require.NoError(t, err)
	d, _, err := r.DeploymentDetail(ctx, tid, history[0].ID)
	require.NoError(t, err)
	p, err := d.FrozenPlan()
	require.NoError(t, err)
	require.NoError(t, r.authorizedDeployment(ctx, d, now))
	require.NoError(t, s.WriteEnvironment(ctx, tid, env, "qa", "", "protected", false))
	require.ErrorIs(t, s.InspectPlan(ctx, &p), delivery.ErrProtected)
	require.ErrorIs(t, r.authorizedDeployment(ctx, d, now), delivery.ErrProtected)
	require.Equal(t, "AUTHORITY_CHANGED", s.observe(ctx, d).Error)
	require.NoError(t, r.db.Model(&d).UpdateColumn("status", "failed").Error)
	in := delivery.PlanRequest{ReleaseID: d.ReleaseID, ConfigVersion: d.ConfigVersion, ExpectedGeneration: d.Generation, RestoreFrom: d.RestoreFrom}
	plan, err := r.PreviewDeployment(ctx, tid, binding, in, now)
	require.NoError(t, err)
	require.Equal(t, "protected", plan.AccessLevel)
	plan.Components[0].Changes = p.Components[0].Changes
	req := delivery.Request{PlanRequest: in, ExpiresAt: plan.ExpiresAt, PlanHash: delivery.Hash(plan), Reason: "protected recovery"}
	queue := func(user, mid uuid.UUID) error {
		op := testOperation(user.String(), uuid.NewString(), now)
		op.Type, op.ScopeType, op.TeamID = operation.TypeDeploymentRequest, operation.ScopeTeam, &tid
		return submitDeliveryAction(ctx, r, op, func(tx *Repository) error {
			return tx.QueueDeployment(ctx, op.ID, tid, binding, user, mid, req, plan, func() time.Time { return now })
		})
	}
	require.ErrorIs(t, queue(d.ActorID, d.MembershipID), delivery.ErrProtected)
	user := seedUser(t, r.db, identity.UserStatusActive, uuid.NewString()+"@example.org")
	m := seedMembership(t, r.db, user.ID, tid.String(), team.RoleAdmin, team.MembershipStatusActive, now.Add(-time.Minute), nil)
	actor, mid := uuid.MustParse(user.ID), uuid.MustParse(m.ID)
	require.ErrorIs(t, queue(actor, mid), delivery.ErrProtected)
	setRole := func(role team.Role) {
		require.NoError(t, r.db.Model(&membershipRow{}).Where("id=?", mid).Update("role", role).Error)
	}
	setRole(team.RoleRelease)
	stale := plan
	stale.AccessLevel = "normal"
	req.PlanHash = delivery.Hash(stale)
	require.ErrorIs(t, queue(actor, mid), delivery.ErrConflict)
	req.PlanHash = delivery.Hash(plan)
	require.NoError(t, queue(actor, mid))
	history, err = r.ListDeployments(ctx, tid, binding)
	require.NoError(t, err)
	d, _, err = r.DeploymentDetail(ctx, tid, history[0].ID)
	require.NoError(t, err)
	require.NoError(t, r.authorizedDeployment(ctx, d, now))
	setRole(team.RoleAdmin)
	require.ErrorIs(t, r.authorizedDeployment(ctx, d, now), delivery.ErrProtected)
	setRole(team.Roles(team.RoleRelease, team.RoleAdmin))
	require.NoError(t, r.authorizedDeployment(ctx, d, now))
	require.NoError(t, r.db.Model(&d).UpdateColumn("status", "succeeded").Error)
	require.NoError(t, r.saveObservation(ctx, d, now.Add(time.Second), delivery.RuntimeState{Health: "healthy"}))
	verify := func(user, member uuid.UUID) error {
		op := testOperation(user.String(), uuid.NewString(), now.Add(2*time.Second))
		op.Type, op.ScopeType, op.TeamID = operation.TypeDeploymentVerify, operation.ScopeTeam, &tid
		return submitDeliveryAction(ctx, r, op, func(tx *Repository) error {
			return tx.QueueDeploymentVerification(ctx, op.ID, tid, d.ID, user, member, 1, op.CreatedAt)
		})
	}
	require.ErrorIs(t, verify(history[1].ActorID, history[1].MembershipID), delivery.ErrProtected)
	require.NoError(t, verify(actor, mid))
	v, err := r.ClaimVerification(ctx, now.Add(3*time.Second))
	require.NoError(t, err)
	require.True(t, r.VerificationAllowed(ctx, v, now.Add(3*time.Second)))
	setRole(team.RoleAdmin)
	require.False(t, r.VerificationAllowed(ctx, v, now.Add(3*time.Second)))
	setRole(team.RoleRelease)
	require.NoError(t, s.WriteEnvironment(ctx, tid, env, "qa", "", "approval", false))
	require.False(t, r.VerificationAllowed(ctx, v, now.Add(3*time.Second)))
	v.Status = "passed"
	require.NoError(t, r.FinishVerification(ctx, v, now.Add(3*time.Second)))
	saved, err := r.FindVerification(ctx, tid, uuid.MustParse(v.ID))
	require.NoError(t, err)
	require.Equal(t, "inconclusive", saved.Status)
	require.Equal(t, "ACCESS_CHANGED", saved.Reason)
	require.ErrorIs(t, r.authorizedDeployment(ctx, d, now), delivery.ErrProtected)
	require.ErrorIs(t, s.InspectPlan(ctx, &plan), delivery.ErrProtected)
	in.ExpectedGeneration, in.ConfigVersion = d.Generation, d.ConfigVersion
	_, err = r.PreviewDeployment(ctx, tid, binding, in, now)
	require.ErrorIs(t, err, delivery.ErrProtected)
}
