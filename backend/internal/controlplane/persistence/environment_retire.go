package persistence

import (
	"context"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/delivery"
	"rock/internal/controlplane/resources"
)

func (l namespaceLifecycle) advance(tx *gorm.DB, status string, fields map[string]any) error {
	fields["status"], fields["version"] = status, l.Version+1
	res := tx.Model(&namespaceLifecycle{}).Where("id=? AND source='rock' AND uid=? AND version=? AND status=? AND active_marker=1", l.ID, l.UID, l.Version, l.Status).Updates(fields)
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return ErrEnvironmentConflict
	}
	return nil
}

// Every deployment (including queued and uncertain ones) requires a binding
// via its configuration FK. Reject any binding, not just active deployments.
func (l namespaceLifecycle) unused(tx *gorm.DB) error {
	for _, q := range []*gorm.DB{
		tx.Model(&delivery.Binding{}).Where("environment_id=? OR namespace_uid=? OR namespace=?", l.EnvironmentID, l.UID, l.Name),
		tx.Model(&delivery.DiscoveryImport{}).Where("namespace_uid=? OR namespace=?", l.UID, l.Name),
		tx.Model(&delivery.Claim{}).Where("namespace=?", l.Name),
		tx.Model(&resources.ResourceSubmission{}).Where("(namespace_uid=? OR namespace=?) AND status IN ('creating','unknown','uncertain')", l.UID, l.Name),
		tx.Model(&credential.DeploymentTarget{}).Where("namespace=? AND environment_id<>?", l.Name, l.EnvironmentID),
	} {
		if err := rejectEnvironmentReferences(q); err != nil {
			return err
		}
	}
	return nil
}

func (s *EnvironmentLifecycle) Retire(ctx context.Context, a EnvironmentActor, tid, id uuid.UUID, version int, confirm string) (EnvironmentResult, error) {
	if tid == uuid.Nil || id == uuid.Nil || version < 1 || confirm == "" {
		return EnvironmentResult{}, ErrEnvironmentInput
	}
	cmd := newEnvironmentCommand(a, "environment.delete", tid, id, []any{version, confirm})
	cmd, _, err := s.environmentWrite(ctx, cmd, func(tx *gorm.DB, c *environmentCommand) error {
		var e credential.DeliveryEnvironment
		if err := tx.Clauses(envLock).Where("id=? AND team_id=?", id, tid).Take(&e).Error; err != nil {
			return err
		}
		if e.Status != "active" || e.TypeID == nil || e.DeletedAt != nil || e.Name != confirm || e.Version != version {
			return ErrEnvironmentConflict
		}
		var l namespaceLifecycle
		if err := ownedLifecycle(tx).Clauses(envLock).Where("l.environment_id=? AND l.team_id=? AND l.status='active' AND l.deleted_at IS NULL", id, tid).Take(&l).Error; err != nil {
			return err
		}
		var g namespaceGrant
		if err := tx.Clauses(envLock).Where("namespace=? AND team_id=? AND environment_id=? AND uid=?", l.Name, tid, id, l.UID).Take(&g).Error; err != nil {
			return err
		}
		var targets []credential.DeploymentTarget
		if err := tx.Clauses(envLock).Where("team_id=? AND environment_id=?", tid, id).Find(&targets).Error; err != nil {
			return err
		}
		if len(targets) != 1 || targets[0].Namespace != l.Name || targets[0].Kind != "kubernetes" || targets[0].Endpoint != "" || targets[0].CAPEM != "" || targets[0].KeyID != "" || len(targets[0].Ciphertext) != 0 {
			return ErrEnvironmentConflict
		}
		// ClaimPreflight can only transition checked -> creating. Locking and
		// invalidating checked plans closes that race before testing for writers.
		if err := tx.Model(&resources.ResourceSubmission{}).Where("namespace_uid=? AND status='checked'", l.UID).Update("status", "revoked").Error; err != nil {
			return err
		}
		if err := l.unused(tx); err != nil {
			return err
		}
		targetID, err := uuid.Parse(targets[0].ID)
		if err != nil || targetID == uuid.Nil {
			return ErrEnvironmentConflict
		}
		if err := targetUnused(tx, tid, targetID); err != nil {
			return err
		}
		if err := storeGrant(tx, &a.ID, (*resources.Grant)(&g), nil); err != nil {
			return err
		}
		// Retain target IDs but make old versions and namespace lookups unusable.
		if err := tx.Model(&targets[0]).Updates(map[string]any{"name": "retired-" + targets[0].ID, "namespace": "", "version": gorm.Expr("version+1")}).Error; err != nil {
			return err
		}
		now := time.Now().UTC()
		res := tx.Model(&e).Where("version=? AND status='active'", version).Updates(map[string]any{"status": "deleted", "deleted_at": now, "active_marker": nil, "version": version + 1})
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrEnvironmentConflict
		}
		c.Status = "pending"
		return l.advance(tx, "pending", map[string]any{"deleted_at": now, "deleted_by": a.ID})
	})
	return cmd.EnvironmentResult, err
}
