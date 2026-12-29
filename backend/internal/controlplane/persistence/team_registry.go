package persistence

import (
	"context"
	"errors"
	"github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/projectci"
)

type teamRegistryRow struct {
	projectci.TeamRegistry `gorm:"embedded"`
	KeyID                  string
	Ciphertext             []byte
}

func (teamRegistryRow) TableName() string { return "team_registries" }
func (r *Repository) ListTeamRegistries(ctx context.Context, id uuid.UUID) ([]projectci.TeamRegistry, error) {
	settings := []projectci.TeamRegistry{}
	err := r.db.WithContext(ctx).Table("team_registries").Where("team_id = ?", id.String()).Order("registry_key").Find(&settings).Error
	return settings, err
}
func (r *Repository) FindTeamRegistry(ctx context.Context, id uuid.UUID, key string) (*projectci.TeamRegistry, error) {
	var settings projectci.TeamRegistry
	err := r.db.WithContext(ctx).Table("team_registries").Where("team_id = ? AND registry_key = ?", id.String(), projectci.RegistryKey(key)).Take(&settings).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return &settings, err
}
func registryBinding(c projectci.TeamRegistry) string {
	return c.TeamID + "\x00" + c.Endpoint + "\x00" + c.Username
}
func (s *ProjectCIStore) SaveTeamRegistry(ctx context.Context, c projectci.TeamRegistry, originalKey, password string) error {
	current, err := s.FindTeamRegistry(ctx, uuid.MustParse(c.TeamID), originalKey)
	if err != nil {
		return err
	}
	expected := c.Version
	if c.Category == "" {
		c.Category = "image"
		if current != nil {
			c.Category = current.Category
		}
	}
	if current == nil && expected != 0 || current != nil && (expected != current.Version || current.Category != c.Category) {
		return projectci.ErrConflict
	}
	c.Version++
	row := teamRegistryRow{TeamRegistry: c}
	update := map[string]any{"endpoint": c.Endpoint, "namespace": c.Namespace, "username": c.Username, "version": c.Version}
	update["category"] = c.Category
	switch {
	case c.Username == "":
		update["key_id"] = ""
		update["ciphertext"] = nil
	case password != "":
		e, err := s.vault.SealRegistryPassword(registryBinding(c), password)
		if err != nil {
			return err
		}
		row.KeyID, row.Ciphertext = e.KeyID, e.Ciphertext
		update["key_id"], update["ciphertext"] = e.KeyID, e.Ciphertext
	case current == nil || registryBinding(*current) != registryBinding(c):
		return projectci.ErrCredential
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if current == nil {
			return tx.Create(&row).Error
		}
		update["registry_key"] = c.RegistryKey
		result := tx.Table(row.TableName()).Where("team_id = ? AND registry_key = ? AND version = ?", c.TeamID, originalKey, expected).Updates(update)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return projectci.ErrConflict
		}
		if originalKey == c.RegistryKey {
			return nil
		}
		return tx.Model(&projectCIConfigRow{}).Where("team_id = ? AND registry_key = ?", c.TeamID, originalKey).
			Updates(map[string]any{"registry_key": c.RegistryKey, "version": gorm.Expr("version + 1")}).Error
	})
	var duplicate *mysql.MySQLError
	if postgresError(err, "23505") || errors.Is(err, gorm.ErrDuplicatedKey) || (errors.As(err, &duplicate) && duplicate.Number == 1062) {
		return projectci.ErrConflict
	}
	return err
}
func (s *ProjectCIStore) TeamRegistryAccess(ctx context.Context, id uuid.UUID, key string) (projectci.TeamRegistry, []byte, error) {
	var row teamRegistryRow
	err := s.db.WithContext(ctx).Where("team_id=? AND registry_key=?", id.String(), projectci.RegistryKey(key)).Take(&row).Error
	if err != nil || row.Username == "" {
		return row.TeamRegistry, nil, err
	}
	secret, err := s.vault.OpenRegistryPassword(registryBinding(row.TeamRegistry), credential.Envelope{KeyID: row.KeyID, Ciphertext: row.Ciphertext})
	return row.TeamRegistry, secret, err
}
