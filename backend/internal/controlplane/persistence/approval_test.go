package persistence

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/delivery"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/team"
)

func submitDeliveryAction(ctx context.Context, r *Repository, op operation.Operation, fn func(*Repository) error) error {
	_, err := r.RunCommand(ctx, op, func(CommandStore) error { return nil }, func(s CommandStore) error {
		if err := fn(s.(*Repository)); err != nil {
			return err
		}
		return s.UpdateOperationStatus(ctx, op.ID, operation.StatusSucceeded, "", op.CreatedAt)
	})
	return err
}

func exerciseApprovals(t *testing.T, r *Repository, d delivery.Deployment, target delivery.PromotionRequest, admin, adminMember uuid.UUID, now time.Time) {
	t.Helper()
	ctx := context.Background()
	var original credential.DeploymentTarget
	require.NoError(t, r.db.Where("id=?", target.TargetID).Take(&original).Error)
	target.TargetID = uuid.New()
	original.ID, original.Name = target.TargetID.String(), "prod-approval"
	require.NoError(t, r.db.Create(&original).Error)
	manager := func(role team.Role) (uuid.UUID, uuid.UUID) {
		actor := seedUser(t, r.db, identity.UserStatusActive, uuid.NewString()+"@example.org")
		m := seedMembership(t, r.db, actor.ID, d.TeamID.String(), role, team.MembershipStatusActive, now.Add(-time.Minute), nil)
		return uuid.MustParse(actor.ID), uuid.MustParse(m.ID)
	}
	publisher, pubMember := manager(team.RoleRelease)
	reviewer, membership := manager(team.Roles(team.RoleDeveloper, team.RoleRelease))
	if r.db.Dialector.Name() == "sqlite" {
		exerciseStagingPromotion(t, r, d, admin, adminMember, now, nil)
	}
	submit := func(user, member uuid.UUID, in delivery.ApprovalAction, at time.Time) error {
		op := testOperation(user.String(), uuid.NewString(), at)
		op.Type, op.ScopeType, op.TeamID = operation.TypePromotionApproval, operation.ScopeTeam, &d.TeamID
		in.TeamID = d.TeamID
		return submitDeliveryAction(ctx, r, op, func(tx *Repository) error {
			return tx.ApplyApproval(ctx, op.ID, user, member, in, func() time.Time { return at })
		})
	}
	preview := func() delivery.PromotionPreview {
		p, err := r.PreviewPromotion(ctx, d.TeamID, d.ID, target, now)
		require.NoError(t, err)
		require.Equal(t, []string{"PRODUCTION_DISABLED"}, p.Blockers)
		return p
	}
	initial := preview()
	require.Equal(t, "approval", initial.AccessLevel)
	require.Equal(t, "production", initial.Protection)
	require.Empty(t, initial.PlanHash)
	policy := delivery.ApprovalAction{Action: "policy", SubjectID: initial.EnvironmentID, Publisher: publisher, Reviewer: publisher}
	require.ErrorIs(t, submit(admin, adminMember, policy, now), delivery.ErrProtected)
	policy.Reviewer = admin
	require.ErrorIs(t, submit(admin, adminMember, policy, now), delivery.ErrProtected)
	policy.Reviewer = reviewer
	require.ErrorIs(t, submit(publisher, pubMember, policy, now), delivery.ErrProtected)
	require.NoError(t, submit(admin, adminMember, policy, now))
	require.ErrorIs(t, submit(admin, adminMember, policy, now), delivery.ErrConflict)
	p := preview()
	require.NotEmpty(t, p.PlanHash)
	in := delivery.ApprovalAction{Action: "request", SubjectID: d.ID, Target: target, Hash: p.PlanHash, Reason: "test", Recovery: "restore previous version"}
	require.ErrorIs(t, submit(reviewer, membership, in, now), delivery.ErrProtected)
	require.ErrorIs(t, submit(admin, adminMember, in, now), delivery.ErrProtected)
	modified := in
	modified.Target.Replicas++
	require.ErrorIs(t, submit(publisher, pubMember, modified, now), delivery.ErrConflict)
	require.NoError(t, submit(publisher, pubMember, in, now))
	require.ErrorIs(t, submit(publisher, pubMember, in, now), delivery.ErrConflict)
	fetch := func(at time.Time) delivery.PromotionApproval {
		items, err := r.PromotionApprovals(ctx, d.TeamID, d.ID, at)
		require.NoError(t, err)
		require.NotEmpty(t, items)
		return items[0]
	}
	a := fetch(now)
	require.Equal(t, "pending", a.EffectiveStatus)
	require.NoError(t, r.db.Model(&membershipRow{}).Where("id=?", pubMember).Update("role", team.RoleAdmin).Error)
	require.Equal(t, "invalid", fetch(now).EffectiveStatus)
	require.NoError(t, r.db.Model(&membershipRow{}).Where("id=?", pubMember).Update("role", team.RoleRelease).Error)
	inbox, err := r.PendingReviews(ctx, d.TeamID, reviewer, now)
	require.NoError(t, err)
	require.Len(t, inbox, 1)
	require.Equal(t, a.ID, inbox[0].ID)
	inbox, err = r.PendingReviews(ctx, d.TeamID, publisher, now)
	require.NoError(t, err)
	require.Empty(t, inbox)
	others, err := r.PromotionApprovals(ctx, uuid.New(), d.ID, now)
	require.NoError(t, err)
	require.Empty(t, others)
	decision := delivery.ApprovalAction{Action: "approve", SubjectID: a.ID, Hash: a.ReviewHash, Reason: "reviewed"}
	require.ErrorIs(t, submit(publisher, pubMember, decision, now), delivery.ErrProtected)
	require.ErrorIs(t, submit(admin, adminMember, decision, now), delivery.ErrProtected)
	require.ErrorIs(t, submit(reviewer, membership, decision, a.ExpiresAt), delivery.ErrConflict)
	require.Equal(t, "expired", fetch(a.ExpiresAt).EffectiveStatus)
	// The request was valid at entry, but expired while waiting for locks.
	delayed := testOperation(reviewer.String(), uuid.NewString(), now)
	delayed.Type, delayed.ScopeType, delayed.TeamID = operation.TypePromotionApproval, operation.ScopeTeam, &d.TeamID
	require.ErrorIs(t, submitDeliveryAction(ctx, r, delayed, func(tx *Repository) error {
		review := decision
		review.TeamID = d.TeamID
		at := now
		return tx.ApplyApproval(ctx, delayed.ID, reviewer, membership, review, func() time.Time {
			current := at
			at = a.ExpiresAt
			return current
		})
	}), delivery.ErrConflict)
	wrong := decision
	wrong.Hash = p.PlanHash
	require.ErrorIs(t, submit(reviewer, membership, wrong, now), delivery.ErrConflict)
	if r.db.Dialector.Name() == "mysql" {
		// A second connection must not be able to revoke either role between
		// recording the decision and committing the approval transaction.
		probe := testOperation(reviewer.String(), uuid.NewString(), now)
		probe.Type, probe.ScopeType, probe.TeamID = operation.TypePromotionApproval, operation.ScopeTeam, &d.TeamID
		rollback := errors.New("roll back lock probe")
		err := submitDeliveryAction(ctx, r, probe, func(tx *Repository) error {
			review := decision
			review.TeamID = d.TeamID
			if err := tx.ApplyApproval(ctx, probe.ID, reviewer, membership, review, func() time.Time { return now }); err != nil {
				return err
			}
			for _, id := range []uuid.UUID{pubMember, membership} {
				other := r.db.Begin()
				if other.Error != nil {
					return other.Error
				}
				var row string
				err := other.Raw("SELECT id FROM team_memberships WHERE id=? FOR UPDATE NOWAIT", id).Row().Scan(&row)
				other.Rollback()
				var lock *mysql.MySQLError
				if err == nil {
					return errors.New("role can be revoked before approval commit")
				}
				if !errors.As(err, &lock) || lock.Number != 1205 {
					return err
				}
			}
			return rollback
		})
		require.ErrorIs(t, err, rollback)
		require.Equal(t, "pending", fetch(now).EffectiveStatus)
	}
	results := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() { results <- submit(reviewer, membership, decision, now) }()
	}
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	require.NoError(t, first)
	require.ErrorIs(t, second, delivery.ErrConflict)
	signed := fetch(now)
	require.Equal(t, "approved", signed.EffectiveStatus)
	var executions int64
	require.NoError(t, r.db.Table("deployments d").Joins("JOIN application_bindings b ON b.team_id=d.team_id AND b.id=d.binding_id").Where("d.team_id=? AND b.environment_id=?", d.TeamID, initial.EnvironmentID).Count(&executions).Error)
	require.Zero(t, executions)
	inbox, err = r.PendingReviews(ctx, d.TeamID, reviewer, now)
	require.NoError(t, err)
	require.Empty(t, inbox)
	require.Equal(t, reviewer, *signed.DecidedBy)
	require.Equal(t, publisher, signed.RequestedBy)
	require.NotNil(t, signed.DecisionID)
	require.NotNil(t, signed.DecidedAt)
	require.True(t, signed.DecidedAt.Equal(now))
	require.True(t, signed.CreatedAt.Equal(now))
	require.Equal(t, p.PlanHash, signed.PlanHash)
	require.ErrorIs(t, submit(reviewer, membership, decision, now), delivery.ErrConflict)
	require.NoError(t, r.db.Model(&credential.DeploymentTarget{}).Where("id=?", target.TargetID).Update("version", target.TargetVersion+1).Error)
	require.Equal(t, "invalid", fetch(now).EffectiveStatus)
	target.TargetVersion++
	in.Target = target
	in.Hash = preview().PlanHash
	later := now.Add(time.Millisecond)
	require.NoError(t, submit(publisher, pubMember, in, later))
	next := fetch(later)
	require.Equal(t, "pending", next.EffectiveStatus)
	decision.SubjectID = next.ID
	decision.Hash = next.ReviewHash
	require.NoError(t, r.db.Model(&membershipRow{}).Where("id=?", membership).Update("expires_at", later).Error)
	require.ErrorIs(t, submit(reviewer, membership, decision, later), delivery.ErrProtected)
	require.Equal(t, "invalid", fetch(later).EffectiveStatus)
	require.NoError(t, r.db.Model(&membershipRow{}).Where("id=?", membership).Update("expires_at", nil).Error)
	require.NoError(t, r.SetMembershipRoles(ctx, membership, 1, team.RoleDeveloper, later))
	require.NoError(t, r.SetMembershipRoles(ctx, membership, 2, team.Roles(team.RoleDeveloper, team.RoleRelease), later))
	require.Equal(t, "invalid", fetch(later).EffectiveStatus)
	require.ErrorIs(t, submit(reviewer, membership, decision, later), delivery.ErrProtected)
	// Reauthorizing the same users must not bring their previous request back.
	policy.Version = 1
	require.NoError(t, submit(admin, adminMember, policy, later))
	require.Equal(t, "invalid", fetch(later).EffectiveStatus)
	require.ErrorIs(t, submit(reviewer, membership, decision, later), delivery.ErrConflict)
	in.Hash = preview().PlanHash
	later = later.Add(time.Millisecond)
	require.NoError(t, submit(publisher, pubMember, in, later))
	next = fetch(later)
	require.Equal(t, 2, next.PolicyVersion)
	decision.Action, decision.SubjectID, decision.Hash = "reject", next.ID, next.ReviewHash
	require.NoError(t, submit(reviewer, membership, decision, later))
	require.Equal(t, "rejected", fetch(later).EffectiveStatus)
	decision.Action = "approve"
	require.ErrorIs(t, submit(reviewer, membership, decision, later), delivery.ErrConflict)
	policy.Version, policy.Publisher, policy.Reviewer = 2, uuid.Nil, uuid.Nil
	require.NoError(t, submit(admin, adminMember, policy, later))
	require.Empty(t, preview().PlanHash)
	require.ErrorIs(t, submit(publisher, pubMember, in, later), delivery.ErrProtected)
	t.Logf("approval=%s decision=%s policy rotation and rejection verified; no production deployment", signed.ID, *signed.DecisionID)
}
