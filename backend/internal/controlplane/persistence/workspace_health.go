package persistence

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"rock/internal/controlplane/workspace"
)

func (r *Repository) SaveWorkspaceHealth(ctx context.Context, expected workspace.Workspace, observed workspace.Runtime, now time.Time) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row workspaceRow
		query := tx.Where("id = ? AND version = ? AND status = ?", expected.ID.String(), expected.Version, workspace.StatusReady)
		if tx.Dialector.Name() != "sqlite" {
			query = query.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		if err := query.First(&row).Error; err != nil {
			if err == gorm.ErrRecordNotFound {
				return ErrWorkspaceVersionConflict
			}
			return err
		}
		var value workspace.Runtime
		if err := json.Unmarshal(row.RuntimeDetails, &value); err != nil {
			return err
		}
		if value.InstanceID != expected.Runtime.InstanceID || value.AccessGeneration != expected.Runtime.AccessGeneration || observed.Health == nil || observed.Health.CheckedAt == nil || observed.Health.CheckedAt.After(now) || (value.Health != nil && value.Health.CheckedAt != nil && !value.Health.CheckedAt.After(now) && !observed.Health.CheckedAt.After(*value.Health.CheckedAt)) {
			return ErrWorkspaceVersionConflict
		}
		// Fresh observations cannot revive credentials issued before a gap or outage.
		if value.Health == nil || value.CurrentHealth(now).Status == "stale" || (value.IDEReady && !observed.IDEReady) || (value.SSHReady && !observed.SSHReady) || (value.HealthFresh(now) && !observed.HealthFresh(now)) {
			value.AccessGeneration = uuid.NewString()
			if err := tx.Where("workspace_id = ?", row.ID).Delete(&workspaceTicketRow{}).Error; err != nil {
				return err
			}
			if err := tx.Where("workspace_id = ?", row.ID).Delete(&workspaceSessionRow{}).Error; err != nil {
				return err
			}
		}
		value.Health, value.IDEReady, value.SSHReady = observed.Health, observed.IDEReady, observed.SSHReady
		data, err := json.Marshal(value)
		if err != nil {
			return err
		}
		result := tx.Model(&workspaceRow{}).Where("id = ? AND version = ? AND status = ?", row.ID, expected.Version, workspace.StatusReady).Update("runtime_details", data)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return ErrWorkspaceVersionConflict
		}
		return nil
	})
}
