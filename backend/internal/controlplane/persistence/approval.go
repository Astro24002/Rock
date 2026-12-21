package persistence

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/delivery"
	"rock/internal/controlplane/team"
)

type PendingReview struct {
	ID           uuid.UUID `json:"id"`
	BindingID    uuid.UUID `json:"binding_id"`
	DeploymentID uuid.UUID `json:"deployment_id"`
	Environment  string    `json:"environment"`
	ExpiresAt    time.Time `json:"expires_at"`
}

func (r *Repository) PendingReviews(ctx context.Context, tid, user uuid.UUID, now time.Time) ([]PendingReview, error) {
	items := []PendingReview{}
	var candidates []struct {
		delivery.PromotionApproval
		BindingID   uuid.UUID
		Environment string
	}
	err := r.db.WithContext(ctx).Table("promotion_approvals a").
		Select("a.*,b.id AS binding_id,e.name AS environment").
		Joins("JOIN approval_policies p ON p.team_id=a.team_id AND p.environment_id=a.environment_id AND p.version=a.policy_version AND p.reviewer=?", user).
		Joins("JOIN team_delivery_environments e ON e.team_id=a.team_id AND e.id=a.environment_id").
		Joins("JOIN deployments d ON d.team_id=a.team_id AND d.id=a.deployment_id").
		Joins("JOIN application_bindings b ON b.team_id=d.team_id AND b.id=d.binding_id AND b.generation=d.generation").
		Where("a.team_id=? AND a.status='pending' AND a.expires_at>?", tid, now).
		Where("NOT EXISTS (SELECT 1 FROM approval_policies newer WHERE newer.team_id=p.team_id AND newer.environment_id=p.environment_id AND newer.version>p.version)").
		Order("a.expires_at,a.id").Limit(20).Scan(&candidates).Error
	if err != nil {
		return nil, err
	}
	for _, a := range candidates {
		if r.reviewState(ctx, a.PromotionApproval, now) == "pending" {
			items = append(items, PendingReview{ID: a.ID, BindingID: a.BindingID, DeploymentID: a.DeploymentID, Environment: a.Environment, ExpiresAt: a.ExpiresAt})
		}
		if len(items) == 5 {
			break
		}
	}
	return items, nil
}

func (r *Repository) ApprovalPolicy(ctx context.Context, tid, env uuid.UUID) (delivery.ApprovalPolicy, error) {
	db := r.db.WithContext(ctx)
	var p delivery.ApprovalPolicy
	var e credential.DeliveryEnvironment
	if err := db.Where("team_id=? AND id=?", tid, env).Take(&e).Error; err != nil {
		return p, err
	}
	if e.EffectiveAccess() != "approval" {
		return p, delivery.ErrProtected
	}
	err := db.Where("team_id=? AND environment_id=?", tid, env).Order("version DESC").Take(&p).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return delivery.ApprovalPolicy{TeamID: tid, EnvironmentID: env}, nil
	}
	return p, err
}

func (r *Repository) approvalMember(ctx context.Context, tid, user uuid.UUID, role team.Role, now time.Time) team.Membership {
	m, err := r.FindEffectiveMembership(ctx, user, tid, now)
	if err != nil || !m.Membership.Role.Has(role) {
		return team.Membership{}
	}
	return m.Membership
}

func (r *Repository) policyActive(ctx context.Context, p delivery.ApprovalPolicy, now time.Time) bool {
	if p.Publisher == uuid.Nil || p.Reviewer == uuid.Nil {
		return false
	}
	publisher := r.approvalMember(ctx, p.TeamID, p.Publisher, team.RoleRelease, now)
	reviewer := r.approvalMember(ctx, p.TeamID, p.Reviewer, team.RoleRelease, now)
	return matchesApprovalPolicy(p, publisher, reviewer)
}

func matchesApprovalPolicy(p delivery.ApprovalPolicy, publisher, reviewer team.Membership) bool {
	return p.Publisher != p.Reviewer && publisher.ID != uuid.Nil && reviewer.ID != uuid.Nil &&
		publisher.ID == p.PublisherMembership && publisher.Version == p.PublisherVersion &&
		reviewer.ID == p.ReviewerMembership && reviewer.Version == p.ReviewerVersion
}

func (r *Repository) reviewState(ctx context.Context, a delivery.PromotionApproval, now time.Time) string {
	if a.ConsumedBy != nil {
		return "consumed"
	}
	if a.Status != "pending" && a.Status != "approved" {
		return a.Status
	}
	if !now.Before(a.ExpiresAt) {
		return "expired"
	}
	snapshot, err := approvalSnapshot(a)
	if err != nil {
		return "invalid"
	}
	live, err := r.PreviewPromotion(ctx, a.TeamID, a.DeploymentID, snapshot.Target, now)
	if err != nil || live.PlanHash != a.PlanHash {
		return "invalid"
	}
	return a.Status
}

func approvalSnapshot(a delivery.PromotionApproval) (delivery.PromotionPreview, error) {
	var snapshot delivery.PromotionPreview
	if json.Unmarshal(a.Snapshot, &snapshot) != nil || snapshot.Policy == nil || snapshot.Policy.Publisher != a.RequestedBy || snapshot.Policy.Version != a.PolicyVersion || snapshot.EnvironmentID != a.EnvironmentID || snapshot.DeploymentID != a.DeploymentID || a.PlanHash == "" || snapshot.PlanHash != a.PlanHash {
		return snapshot, delivery.ErrConflict
	}
	if a.Status == "approved" && (a.DecisionID == nil || a.DecidedAt == nil || a.DecidedBy == nil || *a.DecidedBy != snapshot.Policy.Reviewer || !a.DecidedAt.Before(a.ExpiresAt)) {
		return snapshot, delivery.ErrConflict
	}
	snapshot.PlanHash = ""
	if delivery.Hash(snapshot) != a.PlanHash {
		return snapshot, delivery.ErrConflict
	}
	return snapshot, nil
}

func (r *Repository) PromotionApprovals(ctx context.Context, tid, deployment uuid.UUID, now time.Time) ([]delivery.PromotionApproval, error) {
	items := []delivery.PromotionApproval{}
	err := r.db.WithContext(ctx).Where("team_id=? AND deployment_id=?", tid, deployment).Order("created_at DESC,id DESC").Limit(20).Find(&items).Error
	if err != nil {
		return nil, err
	}
	for i, a := range items {
		items[i].ReviewHash = a.Digest()
		items[i].EffectiveStatus = r.reviewState(ctx, a, now)
	}
	return items, nil
}

// Keep the users, team and memberships stable through the command commit.
func lockApprovalMember(db *gorm.DB, tid, user uuid.UUID, role team.Role, now time.Time) (team.Membership, error) {
	var row membershipRow
	err := effectiveMembershipQuery(db, user, now).Clauses(clause.Locking{Strength: "SHARE"}).
		Where("team_memberships.team_id=?", tid).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return team.Membership{}, delivery.ErrProtected
	}
	if err != nil {
		return team.Membership{}, err
	}
	if !team.Role(row.Role).Has(role) {
		return team.Membership{}, delivery.ErrProtected
	}
	return mapMembership(row)
}

// All writers serialize on the approval environment. Approval never enqueues a deployment.
func (r *Repository) ApplyApproval(ctx context.Context, op, actor, membership uuid.UUID, in delivery.ApprovalAction, clock func() time.Time) error {
	db := r.db.WithContext(ctx)
	tid, env := in.TeamID, in.SubjectID
	var a delivery.PromotionApproval
	switch in.Action {
	case "policy":
	case "request":
		var target credential.DeploymentTarget
		if err := db.Select("environment_id").Where("team_id=? AND id=?", tid, in.Target.TargetID).Take(&target).Error; err != nil {
			return err
		}
		var err error
		env, err = uuid.Parse(target.EnvironmentID)
		if err != nil {
			return delivery.ErrConflict
		}
	case "approve", "reject":
		if err := db.Select("environment_id").Where("team_id=? AND id=?", tid, in.SubjectID).Take(&a).Error; err != nil {
			return err
		}
		env = a.EnvironmentID
	default:
		return delivery.ErrInvalid
	}
	lock := clause.Locking{Strength: "UPDATE"}
	var e credential.DeliveryEnvironment
	if err := db.Clauses(lock).Where("team_id=? AND id=?", tid, env).Take(&e).Error; err != nil {
		return err
	}
	if e.EffectiveAccess() != "approval" || membership == uuid.Nil {
		return delivery.ErrProtected
	}
	policy, err := r.ApprovalPolicy(ctx, tid, env)
	if err != nil {
		return err
	}
	pub, rev := policy.Publisher, policy.Reviewer
	var admin team.Membership
	if in.Action == "policy" {
		admin, err = lockApprovalMember(db, tid, actor, team.RoleAdmin, clock().UTC())
		if err != nil {
			return err
		}
		if admin.ID != membership {
			return delivery.ErrProtected
		}
		if in.Version != policy.Version {
			return delivery.ErrConflict
		}
		pub, rev = in.Publisher, in.Reviewer
		if pub == uuid.Nil && rev == uuid.Nil && admin.EffectiveAtTime(clock().UTC()) {
			return db.Create(&delivery.ApprovalPolicy{TeamID: tid, EnvironmentID: env, Version: policy.Version + 1, OperationID: op}).Error
		}
	}
	if pub == rev || pub == uuid.Nil || rev == uuid.Nil {
		return delivery.ErrProtected
	}
	publisher, err := lockApprovalMember(db, tid, pub, team.RoleRelease, clock().UTC())
	if err != nil {
		return err
	}
	reviewer, err := lockApprovalMember(db, tid, rev, team.RoleRelease, clock().UTC())
	if err != nil {
		return err
	}
	active := func(at time.Time) bool { return publisher.EffectiveAtTime(at) && reviewer.EffectiveAtTime(at) }
	if in.Action == "policy" {
		now := clock().UTC()
		if !admin.EffectiveAtTime(now) || !active(now) {
			return delivery.ErrProtected
		}
		next := delivery.ApprovalPolicy{TeamID: tid, EnvironmentID: env, Version: policy.Version + 1, OperationID: op, Publisher: in.Publisher, Reviewer: in.Reviewer}
		next.PublisherMembership, next.PublisherVersion = publisher.ID, publisher.Version
		next.ReviewerMembership, next.ReviewerVersion = reviewer.ID, reviewer.Version
		return db.Create(&next).Error
	}
	if !matchesApprovalPolicy(policy, publisher, reviewer) {
		return delivery.ErrProtected
	}
	if in.Action == "request" {
		if actor != policy.Publisher || publisher.ID != membership {
			return delivery.ErrProtected
		}
		var target credential.DeploymentTarget
		if err := db.Clauses(lock).Select("id").Where("team_id=? AND id=? AND environment_id=?", tid, in.Target.TargetID, env).Take(&target).Error; err != nil {
			return err
		}
		now := clock().UTC()
		if !active(now) {
			return delivery.ErrProtected
		}
		preview, err := r.PreviewPromotion(ctx, tid, in.SubjectID, in.Target, now)
		if err != nil {
			return err
		}
		if preview.Policy == nil || preview.PlanHash == "" || preview.PlanHash != in.Hash {
			return delivery.ErrConflict
		}
		now = clock().UTC()
		if !active(now) {
			return delivery.ErrProtected
		}
		q := db.Model(&delivery.PromotionApproval{}).Where("team_id=? AND deployment_id=? AND environment_id=? AND consumed_by IS NULL AND status IN ('pending','approved')", tid, in.SubjectID, env)
		var count int64
		if err := q.Session(&gorm.Session{}).Where("plan_hash=? AND expires_at>?", in.Hash, now).Count(&count).Error; err != nil {
			return err
		}
		if count != 0 {
			return delivery.ErrConflict
		}
		if err := q.Update("status", "superseded").Error; err != nil {
			return err
		}
		snapshot, err := json.Marshal(preview)
		if err != nil {
			return err
		}
		return db.Create(&delivery.PromotionApproval{ID: op, TeamID: tid, DeploymentID: in.SubjectID, EnvironmentID: env, PolicyVersion: policy.Version, PlanHash: in.Hash, Snapshot: snapshot, RequestedBy: actor, Reason: in.Reason, Recovery: in.Recovery, CreatedAt: now, ExpiresAt: now.Add(30 * time.Minute), Status: "pending"}).Error
	}
	if actor != policy.Reviewer || reviewer.ID != membership {
		return delivery.ErrProtected
	}
	if err := db.Clauses(lock).Where("team_id=? AND id=? AND environment_id=?", tid, in.SubjectID, env).Take(&a).Error; err != nil {
		return err
	}
	if a.RequestedBy == actor {
		return delivery.ErrProtected
	}
	if a.Status != "pending" || a.Digest() != in.Hash || policy.Version != a.PolicyVersion {
		return delivery.ErrConflict
	}
	var snapshot delivery.PromotionPreview
	if json.Unmarshal(a.Snapshot, &snapshot) != nil {
		return delivery.ErrConflict
	}
	var target credential.DeploymentTarget
	if err := db.Clauses(lock).Select("id").Where("team_id=? AND id=? AND environment_id=?", tid, snapshot.Target.TargetID, env).Take(&target).Error; err != nil {
		return err
	}
	now := clock().UTC()
	if !active(now) {
		return delivery.ErrProtected
	}
	if r.reviewState(ctx, a, now) != "pending" {
		return delivery.ErrConflict
	}
	now = clock().UTC()
	if !active(now) {
		return delivery.ErrProtected
	}
	status := "rejected"
	if in.Action == "approve" {
		status = "approved"
	}
	result := db.Model(&a).Where("status='pending' AND expires_at>?", now).Updates(map[string]any{"status": status, "decided_by": actor, "decision_id": op, "decided_at": now, "comment": in.Reason})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return delivery.ErrConflict
	}
	return nil
}
