package persistence

import (
	"context"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"rock/internal/controlplane/artifact"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/delivery"
	"rock/internal/controlplane/outbox"
	"rock/internal/controlplane/projectci"
)

func (r *Repository) ClaimDeployment(ctx context.Context, now time.Time) (delivery.Lease, error) {
	claim, err := r.claimEvent(ctx, now, outbox.EventDeploymentRequested, outbox.AggregateTypeDeployment)
	if err != nil {
		return delivery.Lease{}, err
	}
	l := delivery.Lease{MessageID: claim.MessageID, Token: claim.Token}
	db := r.db.WithContext(ctx)
	if err = db.Where("id=? AND status IN ('queued','applying','observing')", claim.RunID).Take(&l.Deployment).Error; err != nil {
		return l, err
	}
	err = db.Where("deployment_id=?", claim.RunID).Order("id").Find(&l.Events).Error
	return l, err
}

func (r *Repository) authorizedDeployment(ctx context.Context, d delivery.Deployment, now time.Time) error {
	frozen, err := d.FrozenPlan()
	if err != nil {
		return err
	}
	in := delivery.PlanRequest{ReleaseID: d.ReleaseID, ConfigVersion: d.ConfigVersion, ExpectedGeneration: d.Generation}
	var p delivery.Plan
	if frozen.ApprovedStaging() {
		in.ApprovalID = &frozen.Approval.ID
		p, err = r.previewApproved(ctx, d.TeamID, d.BindingID, in, now, &d)
	} else {
		if err = r.deploymentAccess(ctx, frozen, d.ActorID, d.MembershipID, now); err != nil {
			return err
		}
		p, err = r.PreviewDeployment(ctx, d.TeamID, d.BindingID, in, now)
	}
	if err != nil {
		return err
	}
	if !matchesSubmittedPlan(d, frozen, p) {
		return delivery.ErrConflict
	}
	return nil
}

func (s *ProjectCIStore) DeploymentTarget(ctx context.Context, d delivery.Deployment, p delivery.Plan) (credential.KubeConfig, []byte, error) {
	if delivery.Hash(p) != d.PlanHash {
		return credential.KubeConfig{}, nil, delivery.ErrConflict
	}
	if err := s.authorizedDeployment(ctx, d, time.Now().UTC()); err != nil {
		return credential.KubeConfig{}, nil, err
	}
	return s.planTarget(ctx, p)
}

func (s *ProjectCIStore) RecheckImages(ctx context.Context, d delivery.Deployment) error {
	if err := s.authorizedDeployment(ctx, d, time.Now().UTC()); err != nil {
		return err
	}
	var claims []artifact.Claim
	err := s.db.WithContext(ctx).Table("release_components c").Select("DISTINCT o.id AS origin_id, o.team_id,o.registry_key,o.registry_version,o.registry_namespace AS namespace,a.registry_host,a.repository,a.digest").Joins("JOIN artifact_origins o ON o.team_id=c.team_id AND o.id=c.origin_id").Joins("JOIN artifacts a ON a.team_id=o.team_id AND a.id=o.artifact_id").Where("c.team_id=? AND c.release_id=?", d.TeamID, d.ReleaseID).Scan(&claims).Error
	if err != nil {
		return err
	}
	if len(claims) == 0 {
		return delivery.ErrInvalid
	}
	checks := artifact.Controller{Store: s}
	for _, claim := range claims {
		if checks.Check(ctx, claim).Availability != "available" {
			return delivery.ErrConflict
		}
	}
	return nil
}

func (r *Repository) RecordDeployment(ctx context.Context, l delivery.Lease, e delivery.Event, release bool, now time.Time) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		d := l.Deployment
		lock := clause.Locking{Strength: "UPDATE"}
		// Preserve a returned external result, but never issue another intent
		// or fail an undispatched lease just because its team was disabled.
		returned := release && (e.Code == "SUBMITTED" || e.Code == "UNCONFIRMED" || e.Code == "REJECTED")
		if !returned {
			var row teamRow
			if err := tx.Clauses(clause.Locking{Strength: "SHARE"}).Where("id=?", d.TeamID).Take(&row).Error; err != nil {
				return err
			}
			if !NewRepository(tx).TeamDispatchAllowed(ctx, d.TeamID.String(), d.ID.String()) {
				return projectci.ErrNoWork
			}
		}
		var event outboxRow
		query := tx.Clauses(lock).Where("id=? AND operation_id=? AND aggregate_id=? AND event_type=? AND status='processing' AND lease_token=? AND lease_until>?", l.MessageID, d.ID, d.ID, outbox.EventDeploymentRequested, l.Token, now)
		if err := query.Take(&event).Error; err != nil {
			return projectci.ErrLeaseLost
		}
		var b delivery.Binding
		if err := tx.Clauses(lock).Where("team_id=? AND id=? AND generation=? AND version=?", d.TeamID, d.BindingID, d.Generation, d.ConfigVersion).Take(&b).Error; err != nil {
			return projectci.ErrLeaseLost
		}
		if !release {
			tr := NewRepository(tx)
			tr.VerificationPolicies = r.VerificationPolicies
			if err := tr.authorizedDeployment(ctx, d, now); err != nil {
				return err
			}
			if event.LeaseUntil == nil || event.LeaseUntil.Before(now.Add(10*time.Second)) {
				return projectci.ErrLeaseLost
			}
		}
		e.DeploymentID = d.ID
		e.CreatedAt = now
		if e.Status != "observing" || d.Status != "observing" {
			if err := tx.Create(&e).Error; err != nil {
				return err
			}
		}
		if err := tx.Model(&delivery.Deployment{}).Where("id=? AND team_id=?", d.ID, d.TeamID).Updates(map[string]any{"status": e.Status, "updated_at": now}).Error; err != nil {
			return err
		}
		if !release {
			return nil
		}
		status := outbox.StatusPublished
		if e.Status == "observing" || e.Status == "applying" {
			status = outbox.StatusPending
		}
		if e.Status == "uncertain" || e.Status == "failed" {
			status = outbox.StatusFailed
		}
		return tx.Model(&outboxRow{}).Where("id=?", l.MessageID).Updates(map[string]any{"status": status, "lease_token": nil, "lease_until": nil, "available_at": now.Add(3 * time.Second), "updated_at": now}).Error
	})
}
