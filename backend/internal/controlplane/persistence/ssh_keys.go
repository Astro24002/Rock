package persistence

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"rock/internal/controlplane/sshkey"
	"rock/internal/controlplane/workspace"
)

var ErrSSHKeyExists = errors.New("SSH public key already registered")

type sshKeyRow struct {
	ID          string    `gorm:"type:char(36);primaryKey"`
	UserID      string    `gorm:"type:char(36);not null;index"`
	Name        string    `gorm:"type:varchar(100);not null"`
	PublicKey   string    `gorm:"type:text;not null"`
	Fingerprint string    `gorm:"type:varchar(100);not null;uniqueIndex:uk_ssh_keys_fingerprint"`
	Status      string    `gorm:"type:varchar(20);not null;check:chk_ssh_keys_status,status IN ('active','revoked')"`
	CreatedAt   time.Time `gorm:"not null"`
	RevokedAt   *time.Time
	User        userRow `gorm:"foreignKey:UserID;references:ID;constraint:OnUpdate:RESTRICT,OnDelete:RESTRICT"`
}

func (sshKeyRow) TableName() string { return "user_ssh_keys" }
func mapSSHKey(row sshKeyRow) sshkey.Key {
	return sshkey.Key{ID: uuid.MustParse(row.ID), UserID: uuid.MustParse(row.UserID), Name: row.Name, PublicKey: row.PublicKey, Fingerprint: row.Fingerprint, Status: row.Status, CreatedAt: row.CreatedAt.UTC(), RevokedAt: row.RevokedAt}
}
func (r *Repository) CreateSSHKey(ctx context.Context, key sshkey.Key) error {
	row := sshKeyRow{ID: key.ID.String(), UserID: key.UserID.String(), Name: key.Name, PublicKey: key.PublicKey, Fingerprint: key.Fingerprint, Status: "active", CreatedAt: key.CreatedAt}
	err := r.db.WithContext(ctx).Omit("User").Create(&row).Error
	if catalogueDuplicate(err, "uk_ssh_keys_fingerprint", "user_ssh_keys.fingerprint") {
		return ErrSSHKeyExists
	}
	return err
}
func (r *Repository) ListSSHKeys(ctx context.Context, user uuid.UUID) ([]sshkey.Key, error) {
	var rows []sshKeyRow
	if err := r.db.WithContext(ctx).Where("user_id = ?", user.String()).Order("created_at DESC, id ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	values := make([]sshkey.Key, 0, len(rows))
	for _, row := range rows {
		values = append(values, mapSSHKey(row))
	}
	return values, nil
}
func (r *Repository) FindSSHKey(ctx context.Context, fingerprint string) (sshkey.Key, error) {
	var row sshKeyRow
	err := r.db.WithContext(ctx).First(&row, "fingerprint = ? AND status = 'active'", fingerprint).Error
	if err != nil {
		return sshkey.Key{}, err
	}
	return mapSSHKey(row), nil
}
func (r *Repository) RevokeSSHKey(ctx context.Context, user, id uuid.UUID, now time.Time) error {
	result := r.db.WithContext(ctx).Model(&sshKeyRow{}).Where("id = ? AND user_id = ? AND status = 'active'", id.String(), user.String()).Updates(map[string]any{"status": "revoked", "revoked_at": now})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return gorm.ErrRecordNotFound
	}
	return nil
}
func (r *Repository) WorkspaceSSHKeys(ctx context.Context, w workspace.Workspace) ([]sshkey.Key, error) {
	var rows []sshKeyRow
	now := time.Now().UTC()
	err := r.db.WithContext(ctx).Table("user_ssh_keys AS k").Select("DISTINCT k.*").Joins("JOIN users AS u ON u.id = k.user_id").Joins("JOIN team_memberships AS m ON m.user_id = u.id").Joins("JOIN teams AS t ON t.id = m.team_id").
		Where("k.status = 'active' AND u.status = 'active' AND t.status = 'active' AND m.team_id = ? AND m.status = 'active' AND m.effective_at <= ? AND (m.expires_at IS NULL OR m.expires_at > ?) AND (m.role IN ('admin','admin,developer','admin,release_manager','admin,developer,release_manager') OR (m.user_id = ? AND m.role IN ('developer','developer,release_manager')))", w.TeamID.String(), now, now, w.OwnerUserID.String()).Order("k.fingerprint ASC").Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	values := make([]sshkey.Key, 0, len(rows))
	for _, row := range rows {
		values = append(values, mapSSHKey(row))
	}
	return values, nil
}
