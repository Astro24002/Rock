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
)

// Read one consistent database snapshot. No cluster calls, production credentials or resource claims.
func (r *Repository) PreviewPromotion(ctx context.Context, team, id uuid.UUID, in delivery.PromotionRequest, now time.Time) (delivery.PromotionPreview, error) {
	var result delivery.PromotionPreview
	if in.TargetID == uuid.Nil || in.TargetVersion < 1 || !in.Resources.Valid() {
		return result, delivery.ErrInvalid
	}
	err := r.db.WithContext(ctx).Transaction(func(db *gorm.DB) error {
		tx := &Repository{db: db, VerificationPolicies: r.VerificationPolicies}
		var d delivery.Deployment
		if err := db.Where("team_id=? AND id=?", team, id).Take(&d).Error; err != nil {
			return err
		}
		p, err := d.FrozenPlan()
		if err != nil {
			return err
		}
		if p.Protection != "test" {
			return delivery.ErrProtected
		}
		var target credential.DeploymentTarget
		if err := db.Select("environment_id,name,namespace,version").Where("team_id=? AND id=? AND kind='kubernetes'", team, in.TargetID).Take(&target).Error; err != nil {
			return err
		}
		if target.Version != in.TargetVersion {
			return delivery.ErrConflict
		}
		var env credential.DeliveryEnvironment
		if err := db.Where("team_id=? AND id=?", team, target.EnvironmentID).Take(&env).Error; err != nil {
			return err
		}
		if env.EffectiveAccess() != "approval" || env.ID == p.Binding.EnvironmentID.String() {
			return delivery.ErrProtected
		}

		check, err := tx.jointStatus(ctx, d, p, now)
		if err != nil {
			return err
		}
		blockers := check.Blockers
		if !check.Valid {
			blockers = append(blockers, "JOINT_VERIFICATION_REQUIRED")
		}
		for i := range p.Components {
			p.Components[i].Changes = nil
		}
		result = delivery.PromotionPreview{DeploymentID: d.ID, ReleaseID: d.ReleaseID, Revision: p.Revision, Components: p.Components, Source: p.Resources, Target: in, Environment: env.Name, Namespace: target.Namespace, Blockers: blockers}
		result.Protection, result.AccessLevel = env.Protection, env.EffectiveAccess()
		result.EnvironmentID, err = uuid.Parse(env.ID)
		if err != nil {
			return err
		}
		result.TargetName, result.SourceHash = target.Name, d.PlanHash
		if env.Protection == "staging" {
			var b delivery.Binding
			err := db.Where("team_id=? AND application_id=? AND environment_id=? AND target_id=? AND namespace=? AND mode='direct'", team, p.Binding.ApplicationID, env.ID, in.TargetID, target.Namespace).Take(&b).Error
			if err == nil {
				var cfg delivery.Config
				if err := db.Where("team_id=? AND binding_id=? AND version=?", team, b.ID, b.Version).Take(&cfg).Error; err != nil {
					return err
				}
				if cfg.TargetVersion == in.TargetVersion && cfg.Resources == in.Resources {
					result.Destination, result.ConfigHash = &b, cfg.ContentHash
				} else {
					result.Blockers = append(result.Blockers, "STAGING_CONFIG_MISMATCH")
				}
			} else if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
		}
		if env.Protection == "production" {
			result.Blockers = append(result.Blockers, "PRODUCTION_DISABLED")
		} else if result.Destination == nil {
			result.Blockers = append(result.Blockers, "APPROVAL_EXECUTION_DISABLED")
		}
		if check.Valid {
			result.VerificationID = check.Latest.ID
			policy, err := tx.ApprovalPolicy(ctx, team, result.EnvironmentID)
			if err != nil {
				return err
			}
			if tx.policyActive(ctx, policy, now) {
				result.Policy = &policy
				result.PlanHash = delivery.Hash(result)
			}
		}
		return nil
	})
	return result, err
}

// Reconstruct the submitted plan with fresh evidence; ignore only the original
// request deadline, the consumed generation and cluster write preconditions.
func matchesSubmittedPlan(d delivery.Deployment, frozen, current delivery.Plan) bool {
	current.ExpiresAt = frozen.ExpiresAt
	current.Binding.Generation--
	current.RestoreFrom = frozen.RestoreFrom
	current.Maintenance = frozen.Maintenance
	if len(frozen.Components) != len(current.Components) {
		return false
	}
	// Do not attach old preconditions to a caller's subsequent preview.
	current.Components = append([]delivery.PlannedComponent(nil), current.Components...)
	for i, c := range frozen.Components {
		current.Components[i].Changes = c.Changes
	}
	return delivery.Hash(current) == d.PlanHash
}

func (r *Repository) testSource(ctx context.Context, d delivery.Deployment, p delivery.Plan, now time.Time) ([]string, error) {
	if p.Protection != "test" {
		return nil, delivery.ErrProtected
	}
	team := d.TeamID
	current, err := r.PreviewDeployment(ctx, team, d.BindingID, delivery.PlanRequest{ReleaseID: d.ReleaseID, ConfigVersion: d.ConfigVersion, ExpectedGeneration: d.Generation}, now)
	var blockers []string
	if errors.Is(err, application.ErrUnverified) {
		blockers = append(blockers, "PROJECT_EVIDENCE_INVALID")
	} else if err != nil {
		return nil, err
	} else if !matchesSubmittedPlan(d, p, current) {
		return nil, delivery.ErrConflict
	}
	if d.Status != "succeeded" {
		blockers = append(blockers, "SOURCE_NOT_SUCCEEDED")
	}
	items, err := r.RuntimeOverview(ctx, team, d.BindingID, now)
	if err != nil {
		return nil, err
	}
	item := items[0]
	if item.DeploymentID == nil || *item.DeploymentID != d.ID || item.Protection != "test" {
		return nil, delivery.ErrConflict
	}
	switch item.Runtime.Health {
	case "healthy":
		if item.Runtime.LastSuccess == nil || item.Runtime.LastSuccess.Before(d.UpdatedAt) {
			blockers = append(blockers, "WAIT_FOR_OBSERVATION")
		}
	case "drifted":
		blockers = append(blockers, "SOURCE_DRIFTED")
	default:
		blockers = append(blockers, "SOURCE_NOT_HEALTHY")
	}
	return blockers, nil
}
