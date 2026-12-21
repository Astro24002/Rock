package persistence

import (
	"context"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/deploymentkey"
)

type deploymentKeyRow struct {
	ID              string    `gorm:"type:char(36);primaryKey"`
	CreatedByUserID string    `gorm:"type:char(36);not null"`
	Name            string    `gorm:"type:varchar(100);not null"`
	PublicKey       string    `gorm:"type:text;not null"`
	Fingerprint     string    `gorm:"type:varchar(100);not null;uniqueIndex"`
	Status          string    `gorm:"type:varchar(20);not null"`
	KeyID           *string   `gorm:"type:varchar(64)"`
	Ciphertext      []byte    `gorm:"type:varbinary(256)"`
	CreatedAt       time.Time `gorm:"not null"`
	RevokedAt       *time.Time
}

func (deploymentKeyRow) TableName() string { return "deployment_keys" }

func (r *Repository) CreateDeploymentKey(ctx context.Context, key deploymentkey.Key, userID uuid.UUID, envelope credential.Envelope) error {
	return r.db.WithContext(ctx).Create(&deploymentKeyRow{ID: key.ID.String(), CreatedByUserID: userID.String(), Name: key.Name, PublicKey: key.PublicKey, Fingerprint: key.Fingerprint, Status: key.Status, KeyID: &envelope.KeyID, Ciphertext: envelope.Ciphertext, CreatedAt: key.CreatedAt}).Error
}

func (r *Repository) ListDeploymentKeys(ctx context.Context) ([]deploymentkey.Key, error) {
	var rows []deploymentKeyRow
	if err := r.db.WithContext(ctx).Select("id", "name", "public_key", "fingerprint", "status", "created_at", "revoked_at").Order("created_at DESC, id DESC").Find(&rows).Error; err != nil {
		return nil, err
	}
	result := make([]deploymentkey.Key, 0, len(rows))
	for _, row := range rows {
		id, err := uuid.Parse(row.ID)
		if err != nil {
			return nil, err
		}
		result = append(result, deploymentkey.Key{ID: id, Name: row.Name, PublicKey: row.PublicKey, Fingerprint: row.Fingerprint, Status: row.Status, CreatedAt: row.CreatedAt, RevokedAt: row.RevokedAt})
	}
	return result, nil
}

func (r *Repository) RevokeDeploymentKey(ctx context.Context, id uuid.UUID, now time.Time) error {
	result := r.db.WithContext(ctx).Model(&deploymentKeyRow{}).Where("id = ? AND status = ?", id.String(), "active").Updates(map[string]any{"status": "revoked", "revoked_at": now, "key_id": nil, "ciphertext": nil})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return gorm.ErrRecordNotFound
	}
	return nil
}
