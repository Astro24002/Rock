package persistence

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"rock/internal/controlplane/application"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/delivery"
	"rock/internal/controlplane/verification"
)

func (r *Repository) PreviewDeployment(ctx context.Context, team, id uuid.UUID, in delivery.PlanRequest, now time.Time) (delivery.Plan, error) {
	if in.ApprovalID != nil {
		if *in.ApprovalID == uuid.Nil || in.Maintenance != nil || in.RestoreFrom != nil {
			return delivery.Plan{}, delivery.ErrInvalid
		}
		return r.previewApproved(ctx, team, id, in, now, nil)
	}
	if in.Maintenance != nil {
		if !in.ValidMaintenance() {
			return delivery.Plan{}, delivery.ErrInvalid
		}
		return r.previewMaintenance(ctx, team, id, in, now)
	}
	if in.RestoreFrom != nil {
		return r.restorePlan(ctx, team, id, in, now)
	}
	return r.previewVersion(ctx, team, id, in, now, 0)
}

// A create snapshot predates the assigned UID. Its deployment marker is the
// available baseline until a later snapshot pins the UID.
func (r *Repository) checkMaintenanceBaseline(ctx context.Context, live delivery.Plan) error {
	var current delivery.Deployment
	b := live.Binding
	if err := r.db.WithContext(ctx).Where("team_id=? AND binding_id=? AND generation=? AND status='succeeded'", b.TeamID, b.ID, b.Generation).Take(&current).Error; err != nil {
		return err
	}
	frozen, err := current.FrozenPlan()
	if err != nil || len(frozen.Components) != len(live.Components) {
		return delivery.ErrConflict
	}
	for i, before := range frozen.Components {
		after := live.Components[i]
		if before.ID != after.ID || before.Name != after.Name || len(before.Changes) != 2 || len(after.Changes) != 2 {
			return delivery.ErrConflict
		}
		for j, prior := range before.Changes {
			got := after.Changes[j]
			marker := prior.LastDeployment
			template := prior.TemplateDeployment
			if prior.Action == "create" || prior.Action == "update" {
				marker = current.ID.String()
				// Scaling preserves the Pod template and its earlier marker.
				if prior.Kind == "Deployment" && (frozen.Maintenance == nil || frozen.Maintenance.Action != "scale") {
					template = marker
				}
			}
			if marker == "" || got.Kind != prior.Kind || got.LastDeployment != marker ||
				prior.UID != "" && got.UID != prior.UID || template != "" && got.TemplateDeployment != template {
				return delivery.ErrConflict
			}
		}
	}
	return nil
}

// Maintenance operates on the running release, never on a staged configuration
// or another release supplied by the client. Recheck this inside QueueDeployment.
func (r *Repository) previewMaintenance(ctx context.Context, team, id uuid.UUID, in delivery.PlanRequest, now time.Time) (delivery.Plan, error) {
	var empty delivery.Plan
	p, err := r.previewVersion(ctx, team, id, in, now, 0)
	if err != nil {
		return empty, err
	}
	db := r.db.WithContext(ctx)
	var current delivery.Deployment
	err = db.Where("team_id=? AND binding_id=? AND generation=?", team, id, in.ExpectedGeneration).Take(&current).Error
	if err != nil {
		return empty, err
	}
	frozen, err := current.FrozenPlan()
	if err != nil || current.Status != "succeeded" || current.ReleaseID != in.ReleaseID || current.ConfigVersion != in.ConfigVersion || !matchesSubmittedPlan(current, frozen, p) {
		return empty, delivery.ErrConflict
	}
	p.Maintenance = &delivery.Maintenance{Action: in.Maintenance.Action, BeforeReplicas: p.Resources.Replicas}
	if in.Maintenance.Action == "scale" {
		if p.Resources.Replicas == in.Maintenance.Replicas {
			return empty, delivery.ErrInvalid
		}
		var config delivery.Config
		if err := db.Where("team_id=? AND binding_id=? AND version=?", team, id, in.ConfigVersion).Take(&config).Error; err != nil {
			return empty, err
		}
		p.Resources.Replicas = in.Maintenance.Replicas
		p.Binding.Version++
		p.ConfigHash = delivery.Hash(restoreSetup(p, config))
	}
	return p, nil
}

func (r *Repository) previewVersion(ctx context.Context, team, id uuid.UUID, in delivery.PlanRequest, now time.Time, historical int) (delivery.Plan, error) {
	return r.buildPlan(ctx, team, id, in, now, historical, nil)
}

func (r *Repository) buildPlan(ctx context.Context, team, id uuid.UUID, in delivery.PlanRequest, now time.Time, historical int, grant *delivery.PromotionGrant) (delivery.Plan, error) {
	var p delivery.Plan
	if in.ReleaseID == uuid.Nil || in.ConfigVersion < 1 || in.ExpectedGeneration < 0 {
		return p, delivery.ErrInvalid
	}
	db := r.db.WithContext(ctx)
	var b delivery.Binding
	if err := db.Where("team_id=? AND id=?", team, id).Take(&b).Error; err != nil {
		return p, err
	}
	if b.Mode != "direct" || b.Version != in.ConfigVersion || b.Generation != in.ExpectedGeneration {
		return p, delivery.ErrConflict
	}
	if historical > 0 {
		b.Version = historical
	}
	var env credential.DeliveryEnvironment
	if err := db.Where("team_id=? AND id=?", team, b.EnvironmentID).Take(&env).Error; err != nil {
		return p, err
	}
	if grant == nil && !env.AllowDirect() || grant != nil && !env.ApprovalStaging() {
		return p, delivery.ErrProtected
	}
	var config delivery.Config
	if err := db.Where("team_id=? AND binding_id=? AND version=?", team, b.ID, b.Version).Take(&config).Error; err != nil {
		return p, err
	}
	var target credential.DeploymentTarget
	if err := db.Select("version,namespace").Where("team_id=? AND environment_id=? AND id=? AND kind='kubernetes'", team, b.EnvironmentID, b.TargetID).Take(&target).Error; err != nil {
		return p, err
	}
	setup := delivery.Setup{ApplicationID: b.ApplicationID, EnvironmentID: b.EnvironmentID, TargetID: b.TargetID, TargetVersion: target.Version, AppVersion: config.AppVersion, ExpectedVersion: b.Version - 1, Resources: config.Resources}
	if !config.Resources.Valid() || target.Namespace != b.Namespace || config.TargetVersion != target.Version || delivery.Hash(setup) != config.ContentHash {
		return p, delivery.ErrConflict
	}
	var app appRow
	if err := db.Where("team_id=? AND id=?", team, b.ApplicationID).Take(&app).Error; err != nil {
		return p, err
	}
	var row releaseRow
	if err := db.Where("team_id=? AND application_id=? AND id=?", team, b.ApplicationID, in.ReleaseID).Take(&row).Error; err != nil {
		return p, err
	}
	if app.Archived || row.ApplicationVersion != config.AppVersion {
		return p, application.ErrConflict
	}
	if historical == 0 && b.Generation > 0 {
		var newer int64
		err := db.Table("deployments d").Joins("JOIN releases v ON v.team_id=d.team_id AND v.id=d.release_id").Where("d.team_id=? AND d.binding_id=? AND d.generation=? AND v.revision>?", team, id, b.Generation, row.Revision).Count(&newer).Error
		if err != nil {
			return p, err
		}
		if newer != 0 {
			return p, delivery.ErrRecoveryBlocked
		}
	}
	release, err := r.FindRelease(ctx, team, b.ApplicationID, row.Revision)
	if err != nil {
		return p, err
	}
	p = delivery.Plan{Binding: b, ReleaseID: release.ID, Revision: release.Revision, ReleaseHash: release.ContentHash, ConfigHash: config.ContentHash, TargetVersion: target.Version, Protection: env.Protection, Renderer: "stateless-v1", Resources: config.Resources, ExpiresAt: now.UTC().Truncate(time.Second).Add(5 * time.Minute)}
	p.AccessLevel = env.AccessLevel
	p.Approval = grant
	for _, c := range release.Components {
		name := app.Slug + "-" + c.Key
		var count int64
		if err := db.Model(&delivery.Claim{}).Where("team_id=? AND binding_id=? AND component_id=? AND cluster_uid=? AND namespace=? AND name=? AND kind IN ('Deployment','Service')", team, b.ID, c.ID, b.ClusterUID, b.Namespace, name).Count(&count).Error; err != nil {
			return delivery.Plan{}, err
		}
		if count != 2 {
			return delivery.Plan{}, delivery.ErrConflict
		}
		var v verification.Record
		err := db.Where("team_id=? AND project_id=? AND origin_id=?", team, c.ProjectID, c.OriginID).Order("created_at DESC,id DESC").Take(&v).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return delivery.Plan{}, err
		}
		if v.ID != c.VerificationID.String() || v.Image != c.Image || v.Blocker(r.VerificationPolicies[c.ProjectID.String()], now) != "" || !r.VerificationAllowed(ctx, v, now) {
			return delivery.Plan{}, application.ErrUnverified
		}
		if v.ExpiresAt.Before(p.ExpiresAt) {
			p.ExpiresAt = v.ExpiresAt.UTC()
		}
		p.Components = append(p.Components, delivery.PlannedComponent{ID: c.ID, Name: name, Image: c.Image, Port: c.Template.Port, VerificationID: c.VerificationID, PolicyHash: v.PolicyHash, DependsOn: c.DependsOn})
	}
	return p, nil
}
