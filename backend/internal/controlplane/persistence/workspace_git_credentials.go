package persistence

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/outbox"
	"rock/internal/controlplane/workspace"
	"rock/internal/controlplane/workspaceruntime"
)

type WorkspaceGitCredentials struct {
	repository *Repository
	vault      *credential.Vault
}

func NewWorkspaceGitCredentials(r *Repository, vault *credential.Vault) *WorkspaceGitCredentials {
	return &WorkspaceGitCredentials{r, vault}
}

// A consumer must hold the current create-event lease. No HTTP handler uses this source.
func (s *WorkspaceGitCredentials) Load(ctx context.Context, claim workspaceruntime.Claim) (result workspaceruntime.GitCredential, err error) {
	if s.vault == nil {
		return result, workspaceruntime.Fail("WORKSPACE_GIT_ENCRYPTION_UNAVAILABLE")
	}
	err = s.repository.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		r := NewRepository(tx)
		now := time.Now().UTC()
		var event outboxRow
		query := r.runtimeLease(ctx, claim, now).Where("event_type = ?", outbox.EventWorkspaceRequested)
		if tx.Dialector.Name() != "sqlite" {
			query = query.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		if err := query.First(&event).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return workspaceruntime.ErrLeaseLost
			}
			return err
		}
		in, err := r.LoadWorkspaceRuntime(ctx, claim)
		if err != nil {
			return err
		}
		w := in.Workspace
		if w.Status != workspace.StatusProvisioning || w.RepositoryCredentialID == nil {
			return workspaceruntime.Fail("WORKSPACE_GIT_CREDENTIAL_UNAVAILABLE")
		}
		p, err := r.FindProject(ctx, w.ProjectID)
		if err != nil {
			return err
		}
		if p.RepositoryCredentialID == nil || *p.RepositoryCredentialID != *w.RepositoryCredentialID {
			return workspaceruntime.Fail("WORKSPACE_REPOSITORY_BINDING_CHANGED")
		}
		m, err := r.FindUsableProjectGitCredential(ctx, w.TeamID, *w.RepositoryCredentialID, p.RepositoryURL, now)
		if errors.Is(err, credential.ErrNotFound) {
			return workspaceruntime.Fail("WORKSPACE_GIT_CREDENTIAL_UNAVAILABLE")
		}
		if err != nil {
			return err
		}
		var row credentialRow
		if err := tx.Where("id = ? AND status = 'active'", m.ID.String()).First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return workspaceruntime.Fail("WORKSPACE_GIT_CREDENTIAL_UNAVAILABLE")
			}
			return err
		}
		secret, err := s.vault.Open(m, credential.Envelope{KeyID: row.KeyID, Ciphertext: row.Ciphertext})
		if err != nil {
			return workspaceruntime.Fail("WORKSPACE_GIT_CREDENTIAL_UNAVAILABLE")
		}
		result = workspaceruntime.GitCredential{Username: m.Username, Secret: secret}
		return nil
	})
	if err != nil {
		clear(result.Secret)
		return workspaceruntime.GitCredential{}, err
	}
	return result, nil
}
