package persistence

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"rock/internal/controlplane/projectci"

	"rock/internal/controlplane/verification"
)

func (r *Repository) QueueVerification(ctx context.Context, id, teamID, originID, actor, membership uuid.UUID, version int, now time.Time) error {
	var o artifactOriginRow
	db := r.db.WithContext(ctx)
	if err := db.Clauses(clause.Locking{Strength: "UPDATE"}).Where("team_id=? AND id=?", teamID.String(), originID.String()).Take(&o).Error; err != nil {
		return err
	}
	p := r.VerificationPolicies[o.ProjectID]
	if p.TeamID != teamID || p.Version != version || version < 1 || o.Availability != "available" {
		return projectci.ErrConflict
	}
	var image artifactRow
	if err := db.Where("team_id=? AND id=?", o.TeamID, o.ArtifactID).Take(&image).Error; err != nil {
		return err
	}
	server, err := r.FindSystemArgoConfig(ctx)
	if err != nil {
		return err
	}
	if server == nil || !server.Enabled {
		return projectci.ErrNotConfigured
	}
	v := verification.Record{ID: id.String(), TeamID: o.TeamID, OriginID: o.ID, ProjectID: o.ProjectID, RequestedBy: actor.String(), MembershipID: membership.String(), Image: image.RegistryHost + "/" + image.Repository + "@" + image.Digest, PolicyVersion: p.Version, PolicyHash: p.Hash(), Verifier: p.Verifier, ValidHours: p.ValidHours, PlatformVersion: server.Version, Namespace: server.Namespace, WorkflowName: "rock-verify-" + strings.ReplaceAll(id.String(), "-", ""), Status: "pending", CreatedAt: now, NextCheck: now}
	if !r.VerificationAllowed(ctx, v, now) {
		return projectci.ErrConflict
	}
	return db.Create(&v).Error
}

func (r *Repository) VerificationAllowed(ctx context.Context, v verification.Record, now time.Time) bool {
	if v.DeploymentID != "" {
		return r.allowsDeploymentVerification(ctx, v, now)
	}
	p := r.VerificationPolicies[v.ProjectID]
	if p.TeamID.String() != v.TeamID || p.Hash() != v.PolicyHash || !verification.Pinned(v.Image) || p.Verifier != v.Verifier || p.ValidHours != v.ValidHours {
		return false
	}
	m, err := r.FindEffectiveMembership(ctx, uuid.MustParse(v.RequestedBy), p.TeamID, now)
	if err != nil || m.Membership.ID.String() != v.MembershipID || !m.Membership.Role.CanDevelop() {
		return false
	}
	var binding struct{ RegistryHost, Repository, Digest, Endpoint string }
	err = r.db.WithContext(ctx).Table("artifact_origins o").
		Select("a.registry_host, a.repository, a.digest, r.endpoint").
		Joins("JOIN artifacts a ON a.id=o.artifact_id AND a.team_id=o.team_id").
		Joins("JOIN projects p ON p.team_id=o.team_id AND p.id=o.project_id AND p.status='active'").
		Joins("JOIN team_registries r ON r.team_id=o.team_id AND r.registry_key=o.registry_key AND r.version=o.registry_version AND r.category='image'").
		Joins("JOIN system_argo_configs s ON s.id='argo' AND s.enabled=? AND s.version=? AND s.namespace=?", true, v.PlatformVersion, v.Namespace).
		Where("o.id=? AND o.team_id=? AND o.project_id=? AND o.availability='available'", v.OriginID, v.TeamID, v.ProjectID).Take(&binding).Error
	return err == nil && binding.Endpoint == "https://"+binding.RegistryHost && v.Image == binding.RegistryHost+"/"+binding.Repository+"@"+binding.Digest
}

func (r *Repository) FindVerification(ctx context.Context, teamID, id uuid.UUID) (verification.Record, error) {
	var v verification.Record
	err := r.db.WithContext(ctx).Where("team_id=? AND id=?", teamID.String(), id.String()).Take(&v).Error
	return v, err
}

func (r *Repository) ClaimVerification(ctx context.Context, now time.Time) (verification.Record, error) {
	var v verification.Record
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		q := tx.Where("status IN ('pending','running') AND next_check<=?", now).Order("next_check,id").Limit(1)
		q = q.Where(`workflow_uid <> '' OR EXISTS (SELECT 1 FROM teams t LEFT JOIN team_dispatch_holds h ON h.operation_id=verifications.id WHERE t.id=verifications.team_id AND ` + dispatchEnabled + ` )`)
		if tx.Dialector.Name() != "sqlite" {
			q = q.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"})
		}
		res := q.Find(&v)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return projectci.ErrNoWork
		}
		v.Lease = uuid.NewString()
		return tx.Model(&v).Updates(map[string]any{"lease": v.Lease, "next_check": now.Add(time.Minute)}).Error
	})
	return v, err
}

func (r *Repository) FinishVerification(ctx context.Context, v verification.Record, now time.Time) error {
	if v.Status == "passed" && !r.VerificationAllowed(ctx, v, now) {
		v.Status, v.Reason = "inconclusive", "ACCESS_CHANGED"
	}
	if v.Status != "pending" && v.Status != "running" {
		v.FinishedAt = &now
	}
	if v.Status == "passed" {
		expiry := now.Add(time.Hour * time.Duration(v.ValidHours))
		v.ExpiresAt = &expiry
	}
	res := r.db.WithContext(ctx).Model(&v).Where("lease=? AND next_check>? AND status IN ('pending','running')", v.Lease, now).Updates(map[string]any{"lease": "", "next_check": now.Add(5 * time.Second), "status": v.Status, "reason": v.Reason, "step": v.Step, "workflow_uid": v.WorkflowUID, "finished_at": v.FinishedAt, "expires_at": v.ExpiresAt})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return projectci.ErrLeaseLost
	}
	return nil
}
