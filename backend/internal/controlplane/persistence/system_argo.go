package persistence

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/projectci"
)

type systemArgoRow struct {
	ID         string    `gorm:"type:varchar(16);primaryKey"`
	Version    int       `gorm:"not null"`
	ServerURL  string    `gorm:"type:varchar(2048);not null"`
	Namespace  string    `gorm:"type:varchar(63);not null"`
	Enabled    bool      `gorm:"not null"`
	KeyID      string    `gorm:"type:varchar(64);not null"`
	Ciphertext []byte    `gorm:"type:blob;not null"`
	UpdatedBy  string    `gorm:"type:char(36);not null"`
	UpdatedAt  time.Time `gorm:"not null"`
}

func (systemArgoRow) TableName() string { return "system_argo_configs" }

func (r *Repository) FindSystemArgoConfig(ctx context.Context) (*projectci.ServerConfig, error) {
	var row systemArgoRow
	err := r.db.WithContext(ctx).Select("version", "server_url", "namespace", "enabled", "updated_at").Where("id = ?", "argo").Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &projectci.ServerConfig{Version: row.Version, ServerURL: row.ServerURL, Namespace: row.Namespace, Enabled: row.Enabled, HasToken: true, UpdatedAt: row.UpdatedAt.UTC()}, nil
}

func (r *Repository) SaveSystemArgoConfig(ctx context.Context, c projectci.ServerConfig, expected int, by uuid.UUID, envelope *credential.Envelope) error {
	if expected == 0 {
		if envelope == nil {
			return projectci.ErrCredential
		}
		err := r.db.WithContext(ctx).Create(&systemArgoRow{ID: "argo", Version: c.Version, ServerURL: c.ServerURL, Namespace: c.Namespace, Enabled: c.Enabled, KeyID: envelope.KeyID, Ciphertext: envelope.Ciphertext, UpdatedBy: by.String(), UpdatedAt: c.UpdatedAt}).Error
		if catalogueDuplicate(err, "PRIMARY", "system_argo_configs.id") {
			return projectci.ErrConflict
		}
		return err
	}
	updates := map[string]any{"version": c.Version, "server_url": c.ServerURL, "namespace": c.Namespace, "enabled": c.Enabled, "updated_by": by.String(), "updated_at": c.UpdatedAt}
	if envelope != nil {
		updates["key_id"], updates["ciphertext"] = envelope.KeyID, envelope.Ciphertext
	}
	result := r.db.WithContext(ctx).Model(&systemArgoRow{}).Where("id = ? AND version = ?", "argo", expected).Updates(updates)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return projectci.ErrConflict
	}
	return nil
}

func (s *ProjectCIStore) LoadVerificationInput(ctx context.Context) (projectci.Input, error) {
	return s.SystemArgoInput(ctx)
}

func (s *ProjectCIStore) SystemArgoInput(ctx context.Context) (projectci.Input, error) {
	var row systemArgoRow
	err := s.db.WithContext(ctx).Where("id = ?", "argo").Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return projectci.Input{}, projectci.ErrNotConfigured
	}
	if err != nil {
		return projectci.Input{}, err
	}
	token, err := s.vault.OpenSystemArgo(row.ServerURL, credential.Envelope{KeyID: row.KeyID, Ciphertext: row.Ciphertext})
	if err != nil {
		return projectci.Input{}, projectci.ErrCredential
	}
	return projectci.Input{Run: projectci.Run{Configuration: projectci.Config{ServerURL: row.ServerURL, Namespace: row.Namespace, PlatformVersion: row.Version, Enabled: row.Enabled}}, Token: token}, nil
}
