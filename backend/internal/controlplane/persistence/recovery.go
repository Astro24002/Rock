package persistence

import (
	"context"
	"time"

	"github.com/google/uuid"
	"rock/internal/controlplane/delivery"
)

func (r *Repository) DeploymentFeed(ctx context.Context, team uuid.UUID) ([]delivery.FeedEntry, error) {
	items := []delivery.FeedEntry{}
	err := r.db.WithContext(ctx).Table("deployments d").
		Select(`d.id,d.team_id,d.binding_id,d.generation,d.config_version,d.release_id,d.actor_id,d.plan_hash,d.reason,d.status,d.created_at,d.updated_at,
 d.restore_from,d.rollback_safety,a.name AS application,e.name AS environment,u.display_name AS actor,
 CASE WHEN e.protection='production' THEN 'approval' ELSE e.access_level END AS access_level,
 v.revision,b.generation AS current_generation,b.version AS current_version`).
		Joins("JOIN application_bindings b ON b.team_id=d.team_id AND b.id=d.binding_id").
		Joins("JOIN applications a ON a.team_id=b.team_id AND a.id=b.application_id").
		Joins("JOIN team_delivery_environments e ON e.team_id=b.team_id AND e.id=b.environment_id").
		Joins("JOIN releases v ON v.team_id=d.team_id AND v.id=d.release_id").
		Joins("JOIN users u ON u.id=d.actor_id").
		Where("d.team_id=?", team).Order("d.created_at DESC,d.id DESC").Limit(100).Scan(&items).Error
	return items, err
}

// Rebuild a historical release with current evidence. Never replay old Kubernetes preconditions.
func (r *Repository) restorePlan(ctx context.Context, team, id uuid.UUID, in delivery.PlanRequest, now time.Time) (delivery.Plan, error) {
	var empty delivery.Plan
	db := r.db.WithContext(ctx)
	var prior delivery.Deployment
	if err := db.Where("team_id=? AND binding_id=? AND id=? AND status='succeeded' AND generation<?", team, id, *in.RestoreFrom, in.ExpectedGeneration).Take(&prior).Error; err != nil {
		return empty, err
	}
	old, err := prior.FrozenPlan()
	if err != nil || prior.ReleaseID != in.ReleaseID || prior.ConfigVersion > in.ConfigVersion {
		return empty, delivery.ErrRecoveryBlocked
	}
	var safe int64
	if err = db.Model(&delivery.Deployment{}).Where("team_id=? AND binding_id=? AND generation>? AND generation<=? AND status IN ('succeeded','failed') AND rollback_safety='reversible'", team, id, prior.Generation, in.ExpectedGeneration).Count(&safe).Error; err != nil {
		return empty, err
	}
	if safe != in.ExpectedGeneration-prior.Generation {
		return empty, delivery.ErrRecoveryBlocked
	}
	p, err := r.previewVersion(ctx, team, id, in, now, prior.ConfigVersion)
	if err != nil {
		return empty, err
	}
	// Recovery is a new request. Rebuild under a stricter policy, never a weaker
	// one. Snapshots from before access levels were normal direct deployments.
	if old.AccessLevel == "" || old.AccessLevel == "normal" && p.AccessLevel == "protected" {
		old.AccessLevel = p.AccessLevel
	}
	old.Binding.Generation = p.Binding.Generation
	old.ExpiresAt = p.ExpiresAt
	old.RestoreFrom = nil
	old.Maintenance = nil
	for i := range old.Components {
		old.Components[i].Changes = nil
	}
	if delivery.Hash(old) != delivery.Hash(p) {
		return empty, delivery.ErrRecoveryBlocked
	}
	var current, historical delivery.Config
	if err = db.Where("team_id=? AND binding_id=? AND version=?", team, id, in.ConfigVersion).Take(&current).Error; err != nil {
		return empty, err
	}
	if err = db.Where("team_id=? AND binding_id=? AND version=?", team, id, prior.ConfigVersion).Take(&historical).Error; err != nil {
		return empty, err
	}
	if current.TargetVersion != historical.TargetVersion || current.AppVersion != historical.AppVersion {
		return empty, delivery.ErrRecoveryBlocked
	}
	if prior.ConfigVersion != in.ConfigVersion {
		p.Binding.Version = in.ConfigVersion + 1
		p.ConfigHash = delivery.Hash(restoreSetup(p, current))
	}
	p.RestoreFrom = in.RestoreFrom
	return p, nil
}

func restoreSetup(p delivery.Plan, current delivery.Config) delivery.Setup {
	b := p.Binding
	return delivery.Setup{ApplicationID: b.ApplicationID, EnvironmentID: b.EnvironmentID, TargetID: b.TargetID, TargetVersion: p.TargetVersion, AppVersion: current.AppVersion, ExpectedVersion: current.Version, Resources: p.Resources}
}
