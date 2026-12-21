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
	"rock/internal/controlplane/verification"
)

func exerciseJointVerification(t *testing.T, r *Repository, d delivery.Deployment, req delivery.PromotionRequest, now time.Time) {
	ctx := context.Background()
	actor := seedUser(t, r.db, identity.UserStatusActive, uuid.NewString()+"@example.org")
	member := seedMembership(t, r.db, actor.ID, d.TeamID.String(), team.RoleAdmin, team.MembershipStatusActive, now.Add(-time.Minute), nil)
	key := verification.BindingKey(d.BindingID)
	var policy verification.Policy
	for _, v := range r.VerificationPolicies {
		policy = v
	}
	policy.ProjectID = uuid.Nil
	policy.BindingID = &d.BindingID
	r.VerificationPolicies[key] = policy
	submit := func(who, mid uuid.UUID, at time.Time) error {
		op := testOperation(who.String(), uuid.NewString(), at)
		op.Type, op.ScopeType, op.TeamID = operation.TypeDeploymentVerify, operation.ScopeTeam, &d.TeamID
		return submitDeliveryAction(ctx, r, op, func(tx *Repository) error {
			return tx.QueueDeploymentVerification(ctx, op.ID, d.TeamID, d.ID, who, mid, policy.Version, at)
		})
	}
	admin := uuid.MustParse(actor.ID)
	mid := uuid.MustParse(member.ID)
	require.ErrorIs(t, submit(d.ActorID, uuid.New(), now), delivery.ErrProtected)
	require.NoError(t, submit(admin, mid, now))
	require.ErrorIs(t, submit(admin, mid, now.Add(time.Second)), delivery.ErrConflict)
	v, err := r.ClaimVerification(ctx, now)
	require.NoError(t, err)
	require.Equal(t, d.ID.String(), v.DeploymentID)
	require.Empty(t, v.OriginID)
	require.Contains(t, v.Subject, d.PlanHash)
	require.True(t, r.VerificationAllowed(ctx, v, now))
	require.NoError(t, r.db.Model(&membershipRow{}).Where("id=?", mid).Update("role", team.RoleViewer).Error)
	require.False(t, r.VerificationAllowed(ctx, v, now))
	require.NoError(t, r.db.Model(&membershipRow{}).Where("id=?", mid).Update("role", team.RoleDeveloper).Error)
	require.True(t, r.VerificationAllowed(ctx, v, now))
	require.NoError(t, r.db.Model(&membershipRow{}).Where("id=?", mid).Update("role", team.RoleAdmin).Error)
	other := v
	other.Subject = "{}"
	require.False(t, r.VerificationAllowed(ctx, other, now))
	v.Status, v.Step, v.WorkflowUID = "passed", "Succeeded", "joint-uid"
	require.NoError(t, r.FinishVerification(ctx, v, now))
	status := func(at time.Time) JointStatus {
		s, err := r.DeploymentVerification(ctx, d.TeamID, d.ID, at)
		require.NoError(t, err)
		return s
	}
	require.True(t, status(now).Valid)
	preview, err := r.PreviewPromotion(ctx, d.TeamID, d.ID, req, now)
	require.NoError(t, err)
	require.Equal(t, []string{"PRODUCTION_DISABLED"}, preview.Blockers)
	staging := credential.DeliveryEnvironment{ID: uuid.NewString(), TeamID: d.TeamID.String(), Name: "review", Protection: "staging", AccessLevel: "approval"}
	require.NoError(t, r.db.Create(&staging).Error)
	target := credential.DeploymentTarget{ID: uuid.NewString(), TeamID: staging.TeamID, EnvironmentID: staging.ID, Kind: "kubernetes", Name: "review", Ciphertext: []byte{}, KubeConfig: credential.KubeConfig{Namespace: "review", Version: 1}}
	require.NoError(t, r.db.Create(&target).Error)
	review := delivery.PromotionRequest{TargetID: uuid.MustParse(target.ID), TargetVersion: 1, Resources: req.Resources}
	preview, err = r.PreviewPromotion(ctx, d.TeamID, d.ID, review, now)
	require.NoError(t, err)
	require.Equal(t, "approval", preview.AccessLevel)
	require.Equal(t, "staging", preview.Protection)
	require.Equal(t, []string{"APPROVAL_EXECUTION_DISABLED"}, preview.Blockers)
	_, err = NewProjectCIStore(r, nil).TargetIdentity(ctx, d.TeamID, delivery.Setup{EnvironmentID: preview.EnvironmentID, TargetID: review.TargetID, TargetVersion: 1})
	require.ErrorIs(t, err, delivery.ErrProtected)
	exerciseApprovals(t, r, d, req, admin, mid, now)
	changed := policy
	changed.Version++
	r.VerificationPolicies[key] = changed
	require.False(t, status(now).Valid)
	r.VerificationPolicies[key] = policy
	require.NoError(t, r.saveObservation(ctx, d, now.Add(time.Second), delivery.RuntimeState{Health: "drifted"}))
	require.NoError(t, r.saveObservation(ctx, d, now.Add(2*time.Second), delivery.RuntimeState{Health: "healthy"}))
	require.False(t, status(now.Add(2*time.Second)).Valid)
	later := now.Add(3 * time.Second)
	require.NoError(t, submit(admin, mid, later))
	v, err = r.ClaimVerification(ctx, later)
	require.NoError(t, err)
	v.Status, v.Step, v.WorkflowUID = "failed", "Failed", "other-uid"
	require.NoError(t, r.FinishVerification(ctx, v, later))
	latest := status(later)
	require.False(t, latest.Valid)
	require.Equal(t, "failed", latest.Latest.Status)
}
