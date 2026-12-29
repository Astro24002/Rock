package persistence

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/project"
	"rock/internal/controlplane/repobrowse"
	"rock/internal/controlplane/team"
)

type RepositoryBrowserSource struct {
	repository *Repository
	vault      *credential.Vault
}

func NewRepositoryBrowserSource(r *Repository, v *credential.Vault) *RepositoryBrowserSource {
	return &RepositoryBrowserSource{r, v}
}
func (s *RepositoryBrowserSource) Load(ctx context.Context, actor, teamID, projectID uuid.UUID) (repobrowse.Access, error) {
	r := s.repository
	if _, err := r.FindEffectiveMembership(ctx, actor, teamID, time.Now().UTC()); err != nil {
		if errors.Is(err, team.ErrAccessDenied) {
			return repobrowse.Access{}, repobrowse.ErrDenied
		}
		return repobrowse.Access{}, repobrowse.ErrUnavailable
	}
	return s.SyncAccess(ctx, teamID, projectID)
}

func (s *RepositoryBrowserSource) SyncAccess(ctx context.Context, teamID, projectID uuid.UUID) (repobrowse.Access, error) {
	r := s.repository
	var active int64
	if err := r.db.WithContext(ctx).Model(&teamRow{}).Where("id = ? AND status = ?", teamID.String(), team.TeamStatusActive).Count(&active).Error; err != nil {
		return repobrowse.Access{}, repobrowse.ErrUnavailable
	}
	if active == 0 {
		return repobrowse.Access{}, repobrowse.ErrDenied
	}
	p, err := r.FindProject(ctx, projectID)
	if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && (p.TeamID != teamID || p.Status != project.StatusActive)) {
		return repobrowse.Access{}, repobrowse.ErrNotFound
	}
	if err != nil {
		return repobrowse.Access{}, repobrowse.ErrUnavailable
	}
	if p.SourceKind() != project.SourceGit {
		return repobrowse.Access{}, repobrowse.ErrNotFound
	}
	result := repobrowse.Access{Project: p}
	if p.RepositoryCredentialID == nil {
		return result, nil
	}
	m, err := r.FindUsableProjectGitCredential(ctx, teamID, *p.RepositoryCredentialID, p.RepositoryURL, time.Now().UTC())
	if err != nil {
		return repobrowse.Access{}, repobrowse.ErrCredential
	}
	var row credentialRow
	if err := r.db.WithContext(ctx).Select("key_id", "ciphertext").Where("id = ? AND team_id = ? AND status = 'active'", m.ID.String(), teamID.String()).First(&row).Error; err != nil {
		return repobrowse.Access{}, repobrowse.ErrCredential
	}
	secret, err := s.vault.Open(m, credential.Envelope{KeyID: row.KeyID, Ciphertext: row.Ciphertext})
	if err != nil {
		return repobrowse.Access{}, repobrowse.ErrCredential
	}
	result.Username = m.Username
	result.Secret = secret
	return result, nil
}
