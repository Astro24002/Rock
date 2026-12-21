package persistence

import (
	"context"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/delivery"
	"rock/internal/controlplane/team"
)

// Only the worker can supply an accepted deployment. A public preview always
// requires an unused approval and the exact generation reviewed by both users.
func (r *Repository) previewApproved(ctx context.Context, tid, binding uuid.UUID, in delivery.PlanRequest, now time.Time, accepted *delivery.Deployment) (delivery.Plan, error) {
	var empty delivery.Plan
	var a delivery.PromotionApproval
	if err := r.db.WithContext(ctx).Where("team_id=? AND id=?", tid, *in.ApprovalID).Take(&a).Error; err != nil {
		return empty, err
	}
	if a.Status != "approved" || !now.Before(a.ExpiresAt) || (a.ConsumedBy == nil) != (accepted == nil) || accepted != nil && *a.ConsumedBy != accepted.ID {
		return empty, delivery.ErrConflict
	}
	snapshot, err := approvalSnapshot(a)
	if err != nil || snapshot.Destination == nil || snapshot.Protection != "staging" || snapshot.AccessLevel != "approval" || len(snapshot.Blockers) != 0 {
		return empty, delivery.ErrProtected
	}
	dest := *snapshot.Destination
	if dest.TeamID != tid || dest.ID != binding || dest.Version != in.ConfigVersion || snapshot.ReleaseID != in.ReleaseID {
		return empty, delivery.ErrConflict
	}
	live, err := r.PreviewPromotion(ctx, tid, a.DeploymentID, snapshot.Target, now)
	if err != nil {
		return empty, err
	}
	if live.PlanHash == "" || live.Destination == nil {
		return empty, delivery.ErrConflict
	}
	if accepted != nil {
		if accepted.ActorID != a.RequestedBy || accepted.MembershipID != snapshot.Policy.PublisherMembership || accepted.Reason != a.Reason || accepted.ExitPlan != a.Recovery {
			return empty, delivery.ErrProtected
		}
		// Admission advanced exactly one generation. No other changes are allowed.
		live.Destination.Generation--
		dest.Generation++
	}
	live.PlanHash = ""
	if delivery.Hash(live) != a.PlanHash || dest.Generation != in.ExpectedGeneration {
		return empty, delivery.ErrConflict
	}
	grant := &delivery.PromotionGrant{ID: a.ID, Publisher: a.RequestedBy, ReviewHash: a.Digest()}
	p, err := r.buildPlan(ctx, tid, binding, in, now, 0, grant)
	if err != nil {
		return empty, err
	}
	if p.Binding != dest || p.ConfigHash != snapshot.ConfigHash || p.TargetVersion != snapshot.Target.TargetVersion || p.Resources != snapshot.Target.Resources || delivery.Hash(p.Components) != delivery.Hash(snapshot.Components) {
		return empty, delivery.ErrConflict
	}
	if a.ExpiresAt.Before(p.ExpiresAt) {
		p.ExpiresAt = a.ExpiresAt.UTC()
	}
	return p, nil
}

// Serialize with policy rotation and decisions, and keep the evidence source,
// target and both memberships stable until the command and outbox commit.
func lockPromotion(db *gorm.DB, b delivery.Binding, actor, member uuid.UUID, req delivery.Request, clock func() time.Time) error {
	lock := clause.Locking{Strength: "UPDATE"}
	var env credential.DeliveryEnvironment
	if err := db.Clauses(lock).Where("team_id=? AND id=?", b.TeamID, b.EnvironmentID).Take(&env).Error; err != nil {
		return err
	}
	if !env.ApprovalStaging() {
		return delivery.ErrProtected
	}
	var a delivery.PromotionApproval
	if err := db.Clauses(lock).Where("team_id=? AND environment_id=? AND id=?", b.TeamID, b.EnvironmentID, *req.ApprovalID).Take(&a).Error; err != nil {
		return err
	}
	if a.RequestedBy != actor || a.Status != "approved" || a.ConsumedBy != nil || a.DecidedBy == nil {
		return delivery.ErrProtected
	}
	if req.Reason != a.Reason || req.ExitPlan != a.Recovery || req.RollbackSafety != "" && req.RollbackSafety != "unknown" {
		return delivery.ErrConflict
	}
	share := clause.Locking{Strength: "SHARE"}
	var target credential.DeploymentTarget
	if err := db.Clauses(share).Select("id").Where("team_id=? AND environment_id=? AND id=?", b.TeamID, b.EnvironmentID, b.TargetID).Take(&target).Error; err != nil {
		return err
	}
	var source delivery.Deployment
	if err := db.Clauses(share).Select("binding_id,generation").Where("team_id=? AND id=?", b.TeamID, a.DeploymentID).Take(&source).Error; err != nil {
		return err
	}
	var origin delivery.Binding
	if err := db.Clauses(share).Select("id").Where("team_id=? AND id=? AND generation=?", b.TeamID, source.BindingID, source.Generation).Take(&origin).Error; err != nil {
		return err
	}
	publisher, err := lockApprovalMember(db, b.TeamID, actor, team.RoleRelease, clock().UTC())
	if err != nil {
		return err
	}
	reviewer, err := lockApprovalMember(db, b.TeamID, *a.DecidedBy, team.RoleRelease, clock().UTC())
	if err != nil {
		return err
	}
	now := clock().UTC()
	if publisher.ID != member || !publisher.EffectiveAtTime(now) || !reviewer.EffectiveAtTime(now) {
		return delivery.ErrProtected
	}
	return nil
}
