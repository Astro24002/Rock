package persistence

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/projectci"
)

func (s *ProjectCIStore) withTeamCredential(ctx context.Context, teamID, id uuid.UUID, action func(*gorm.DB, credential.Metadata, credential.Envelope) error) error {
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row credentialRow
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("team_id = ? AND id = ? AND ownership = 'team' AND status = 'active'", teamID.String(), id.String()).Take(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return credential.ErrNotFound
		}
		if err != nil {
			return err
		}
		m := credential.Metadata{TeamID: teamID, ID: id, OwnerUserID: uuid.MustParse(row.OwnerUserID), Ownership: "team", Kind: credential.Kind(row.Kind), Status: row.Status, Name: row.Name, Endpoint: row.Endpoint, Username: row.Username, CreatedAt: row.CreatedAt.UTC()}
		return action(tx, m, credential.Envelope{KeyID: row.KeyID, Ciphertext: row.Ciphertext})
	})
}

func (s *ProjectCIStore) EditTeamCredential(ctx context.Context, teamID, id uuid.UUID, name, endpoint, username, replacement string) error {
	return s.withTeamCredential(ctx, teamID, id, func(tx *gorm.DB, m credential.Metadata, e credential.Envelope) error {
		if credential.Normalize(&name, m.Kind, &endpoint, &username) != nil || (replacement != "" && !credential.ValidSecret(replacement)) {
			return projectci.ErrInvalidCredentialEdit
		}
		if replacement == "" {
			if endpoint != m.Endpoint || username != m.Username {
				return projectci.ErrInvalidCredentialEdit
			}
			raw, err := s.vault.Open(m, e)
			if err != nil {
				return err
			}
			defer clear(raw)
			replacement = string(raw)
		}
		m.Name, m.Endpoint, m.Username = name, endpoint, username
		sealed, err := s.vault.Seal(m, replacement)
		if err != nil {
			return err
		}
		err = tx.Model(&credentialRow{}).Where("id = ?", id.String()).Updates(map[string]any{"name": name, "endpoint": endpoint, "username": username, "key_id": sealed.KeyID, "ciphertext": sealed.Ciphertext}).Error
		if catalogueDuplicate(err, "uk_credentials_owner_name", "credentials.team_id") {
			return credential.ErrNameExists
		}
		return err
	})
}

func (s *ProjectCIStore) MapTeamCredential(ctx context.Context, teamID, id, targetID uuid.UUID) (string, error) {
	var target string
	err := s.withTeamCredential(ctx, teamID, id, func(tx *gorm.DB, m credential.Metadata, e credential.Envelope) error {
		var cfg credential.KubeConfig
		var token []byte
		var err error
		if targetID != uuid.Nil {
			cfg, token, err = NewProjectCIStore(NewRepository(tx), s.vault).kubeTarget(ctx, teamID, targetID)
		} else {
			var count int64
			if err := tx.Model(&credential.DeploymentTarget{}).Where("team_id = ? AND kind = 'kubernetes'", teamID.String()).Count(&count).Error; err != nil {
				return err
			}
			if count > 0 {
				return credential.ErrDeploymentInput
			}
			argo, e := NewRepository(tx).FindSystemArgoConfig(ctx)
			if e != nil {
				return e
			}
			if argo == nil {
				return projectci.ErrNotConfigured
			}
			cfg, token, err = credential.PlatformKubeConnection(argo.Namespace)
		}
		if err != nil {
			return err
		}
		defer clear(token)
		raw, err := s.vault.Open(m, e)
		if err != nil {
			return err
		}
		defer clear(raw)
		name, err := credential.MapKubeSecret(ctx, cfg, token, m, raw)
		if err != nil {
			return err
		}
		target = cfg.Namespace + "/" + name
		if m.Kind != credential.GitHTTPS && m.Kind != credential.Registry {
			return nil
		}
		kind := "git"
		if m.Kind == credential.Registry {
			kind = "registry"
		}
		return tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&projectci.SecretRef{TeamID: teamID.String(), Kind: kind, Name: name}).Error
	})
	return target, err
}

func (s *ProjectCIStore) DeleteTeamCredential(ctx context.Context, teamID, id uuid.UUID) error {
	return s.withTeamCredential(ctx, teamID, id, func(tx *gorm.DB, m credential.Metadata, _ credential.Envelope) error {
		if err := NewRepository(tx).RevokeCredential(ctx, teamID, id, m.OwnerUserID, true, time.Now().UTC()); err != nil {
			return err
		}
		return tx.Where("team_id = ? AND name = ?", teamID.String(), "rock-cred-"+id.String()).Delete(&projectci.SecretRef{}).Error
	})
}
