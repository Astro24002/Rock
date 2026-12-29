package persistence

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"rock/internal/controlplane/delivery"
	"rock/internal/controlplane/team"
)

func (r *Repository) ListDeployments(ctx context.Context, team, id uuid.UUID) ([]delivery.DeploymentSummary, error) {
	items := []delivery.DeploymentSummary{}
	maintenance := "JSON_EXTRACT(snapshot, '$.maintenance')"
	if r.db.Dialector.Name() == "postgres" {
		maintenance = "snapshot->>'maintenance'"
	}
	err := r.db.WithContext(ctx).Table("deployments").Select(`id, team_id, binding_id, generation, config_version,
		release_id, actor_id, membership_id, plan_hash, reason, status, created_at, updated_at,
		restore_from, rollback_safety, exit_plan, `+maintenance+` AS maintenance`).
		Where("team_id=? AND binding_id=?", team, id).Order("generation DESC").Limit(20).Find(&items).Error
	return items, err
}

func (r *Repository) DeploymentDetail(ctx context.Context, team, id uuid.UUID) (delivery.Deployment, []delivery.Event, error) {
	db := r.db.WithContext(ctx)
	var d delivery.Deployment
	if err := db.Where("team_id=? AND id=?", team, id).Take(&d).Error; err != nil {
		return d, nil, err
	}
	var events []delivery.Event
	err := db.Where("deployment_id=?", id).Order("id").Find(&events).Error
	return d, events, err
}

func deploymentIdle(db *gorm.DB, b delivery.Binding) error {
	if b.Generation == 0 {
		return nil
	}
	var prior delivery.Deployment
	if err := db.Clauses(clause.Locking{Strength: "UPDATE"}).Select("status").Where("team_id=? AND binding_id=? AND generation=?", b.TeamID, b.ID, b.Generation).Take(&prior).Error; err != nil {
		return err
	}
	if prior.Status != "succeeded" && prior.Status != "failed" {
		return delivery.ErrConflict
	}
	return nil
}

// A shared locking read sees changes committed while waiting for the binding
// and prevents revocation or policy changes until commit. FOR UPDATE here
// would upgrade the user/team FK locks held by competing operation inserts.
func (r *Repository) deploymentAccess(ctx context.Context, p delivery.Plan, actor, membership uuid.UUID, now time.Time) error {
	if actor == uuid.Nil || membership == uuid.Nil || !p.AllowDirect() {
		return delivery.ErrProtected
	}
	b := p.Binding
	var member membershipRow
	err := effectiveMembershipQuery(r.db.WithContext(ctx), actor, now).
		Clauses(clause.Locking{Strength: "SHARE"}).
		Joins("JOIN team_delivery_environments e ON e.team_id=team_memberships.team_id AND e.id=?", b.EnvironmentID).
		Where("team_memberships.id=? AND team_memberships.team_id=? AND e.protection=? AND e.access_level=?", membership, b.TeamID, p.Protection, p.AccessLevel).
		Take(&member).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if err != nil || !team.Role(member.Role).CanDeploy(p.AccessLevel) {
		return delivery.ErrProtected
	}
	return nil
}

func (r *Repository) QueueDeployment(ctx context.Context, id, team, binding, actor, membership uuid.UUID, req delivery.Request, observed delivery.Plan, clock func() time.Time) error {
	db := r.db.WithContext(ctx)
	var b delivery.Binding
	if err := db.Clauses(clause.Locking{Strength: "UPDATE"}).Where("team_id=? AND id=?", team, binding).Take(&b).Error; err != nil {
		return err
	}
	if b.Generation != req.ExpectedGeneration || b.Version != req.ConfigVersion {
		return delivery.ErrConflict
	}
	if err := deploymentIdle(db, b); err != nil {
		return err
	}
	if req.ApprovalID != nil {
		if err := lockPromotion(db, b, actor, membership, req, clock); err != nil {
			return err
		}
	}
	now := clock().UTC()
	p, err := r.PreviewDeployment(ctx, team, binding, req.PlanRequest, now)
	if err != nil {
		return err
	}
	if !p.ApprovedStaging() {
		if err = r.deploymentAccess(ctx, p, actor, membership, now); err != nil {
			return err
		}
	}
	if err = p.Confirm(req, observed, now); err != nil {
		return err
	}
	if p.Maintenance != nil {
		if err = r.checkMaintenanceBaseline(ctx, p); err != nil {
			return err
		}
	}
	snapshot, err := json.Marshal(p)
	if err != nil {
		return err
	}
	switch req.RollbackSafety {
	case "":
		req.RollbackSafety = "unknown"
	case "unknown", "reversible", "irreversible":
	default:
		return delivery.ErrInvalid
	}
	code := "ACCEPTED"
	if p.Maintenance != nil {
		code = "RESTART_ACCEPTED"
		if p.Maintenance.Action == "scale" {
			code = "SCALE_ACCEPTED"
		}
	}
	if req.RestoreFrom != nil || p.Maintenance != nil {
		req.RollbackSafety = "reversible"
		if p.Binding.Version != b.Version {
			var active delivery.Config
			if err = db.Where("team_id=? AND binding_id=? AND version=?", team, binding, b.Version).Take(&active).Error; err != nil {
				return err
			}
			identity := delivery.Identity{ClusterUID: b.ClusterUID, NamespaceUID: b.NamespaceUID, Namespace: b.Namespace}
			if err = r.ConfigureBinding(ctx, id, team, binding, restoreSetup(p, active), identity, now); err != nil {
				return err
			}
			b.Version = p.Binding.Version
		}
	}
	d := delivery.Deployment{ID: id, TeamID: team, BindingID: binding, Generation: b.Generation + 1, ConfigVersion: b.Version, ReleaseID: req.ReleaseID, ActorID: actor, MembershipID: membership, PlanHash: req.PlanHash, Snapshot: snapshot, Reason: req.Reason, Status: "queued", CreatedAt: now, UpdatedAt: now, RestoreFrom: req.RestoreFrom, RollbackSafety: req.RollbackSafety, ExitPlan: req.ExitPlan}
	res := db.Model(&b).Where("generation=? AND version=?", b.Generation, b.Version).Update("generation", gorm.Expr("generation+1"))
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return delivery.ErrConflict
	}
	if err = db.Create(&d).Error; err != nil {
		return err
	}
	if p.ApprovedStaging() {
		at := clock().UTC()
		if !at.Before(req.ExpiresAt) {
			return delivery.ErrConflict
		}
		res = db.Model(&delivery.PromotionApproval{}).Where("team_id=? AND id=? AND status='approved' AND consumed_by IS NULL AND expires_at>?", team, p.Approval.ID, at).Update("consumed_by", id)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return delivery.ErrConflict
		}
		code = "PROMOTION_ACCEPTED"
	}
	return db.Create(&delivery.Event{DeploymentID: id, Status: d.Status, Code: code, CreatedAt: now}).Error
}
