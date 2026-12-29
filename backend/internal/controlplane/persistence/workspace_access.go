package persistence

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"rock/internal/controlplane/workspaceaccess"
)

type workspaceTicketRow struct {
	Hash             string    `gorm:"type:char(64);primaryKey"`
	UserID           string    `gorm:"type:char(36);not null"`
	TeamID           string    `gorm:"type:char(36);not null"`
	ProjectID        string    `gorm:"type:char(36);not null"`
	WorkspaceID      string    `gorm:"type:char(36);not null"`
	InstanceID       string    `gorm:"type:char(64);not null"`
	AccessGeneration string    `gorm:"type:varchar(36);not null;default:''"`
	ExpiresAt        time.Time `gorm:"not null;index"`
	SessionExpiresAt time.Time `gorm:"not null"`
}

func (workspaceTicketRow) TableName() string { return "workspace_access_tickets" }

type workspaceSessionRow workspaceTicketRow

func (workspaceSessionRow) TableName() string { return "workspace_access_sessions" }

func accessRow(g workspaceaccess.Grant) workspaceTicketRow {
	return workspaceTicketRow{Hash: g.Hash, UserID: g.UserID.String(), TeamID: g.TeamID.String(), ProjectID: g.ProjectID.String(), WorkspaceID: g.WorkspaceID.String(), InstanceID: g.InstanceID, AccessGeneration: g.AccessGeneration, ExpiresAt: g.ExpiresAt, SessionExpiresAt: g.SessionExpiresAt}
}
func accessGrant(r workspaceTicketRow) (workspaceaccess.Grant, error) {
	ids := make([]uuid.UUID, 4)
	for i, value := range []string{r.UserID, r.TeamID, r.ProjectID, r.WorkspaceID} {
		id, err := uuid.Parse(value)
		if err != nil {
			return workspaceaccess.Grant{}, err
		}
		ids[i] = id
	}
	return workspaceaccess.Grant{Hash: r.Hash, UserID: ids[0], TeamID: ids[1], ProjectID: ids[2], WorkspaceID: ids[3], InstanceID: r.InstanceID, AccessGeneration: r.AccessGeneration, ExpiresAt: r.ExpiresAt.UTC(), SessionExpiresAt: r.SessionExpiresAt.UTC()}, nil
}

func (r *Repository) SaveWorkspaceTicket(ctx context.Context, g workspaceaccess.Grant, now time.Time) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("expires_at <= ?", now).Delete(&workspaceTicketRow{}).Error; err != nil {
			return err
		}
		if err := tx.Where("expires_at <= ?", now).Delete(&workspaceSessionRow{}).Error; err != nil {
			return err
		}
		row := accessRow(g)
		return tx.Create(&row).Error
	})
}

func (r *Repository) ExchangeWorkspaceTicket(ctx context.Context, hash string, workspaceID uuid.UUID, sessionHash string, now time.Time) (workspaceaccess.Grant, error) {
	var grant workspaceaccess.Grant
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row workspaceTicketRow
		query := tx.Where("hash = ? AND workspace_id = ? AND expires_at > ? AND session_expires_at > ?", hash, workspaceID.String(), now, now)
		if tx.Dialector.Name() != "sqlite" {
			query = query.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		if err := query.First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return workspaceaccess.ErrInvalidCredential
			}
			return err
		}
		// The conditional delete is the single-use claim, also with concurrent gateways.
		result := tx.Where("hash = ? AND workspace_id = ? AND expires_at > ? AND session_expires_at > ?", hash, workspaceID.String(), now, now).Delete(&workspaceTicketRow{})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return workspaceaccess.ErrInvalidCredential
		}
		row.Hash, row.ExpiresAt = sessionHash, row.SessionExpiresAt
		session := workspaceSessionRow(row)
		if err := tx.Create(&session).Error; err != nil {
			return err
		}
		var err error
		grant, err = accessGrant(row)
		return err
	})
	return grant, err
}
func (r *Repository) FindWorkspaceSession(ctx context.Context, hash string, id uuid.UUID, now time.Time) (workspaceaccess.Grant, error) {
	var row workspaceSessionRow
	err := r.db.WithContext(ctx).Where("hash = ? AND workspace_id = ? AND expires_at > ?", hash, id.String(), now).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return workspaceaccess.Grant{}, workspaceaccess.ErrInvalidCredential
	}
	if err != nil {
		return workspaceaccess.Grant{}, err
	}
	return accessGrant(workspaceTicketRow(row))
}
func (r *Repository) DeleteWorkspaceSession(ctx context.Context, hash string) error {
	return r.db.WithContext(ctx).Where("hash = ?", hash).Delete(&workspaceSessionRow{}).Error
}
