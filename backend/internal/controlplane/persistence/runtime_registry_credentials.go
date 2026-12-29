package persistence

import (
	"context"
	"errors"
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/devenvironment"
	"rock/internal/controlplane/environmentbuild"
	"rock/internal/controlplane/environmentcheck"
	"rock/internal/controlplane/outbox"
	"rock/internal/controlplane/workspace"
	"rock/internal/controlplane/workspaceruntime"
)

type RuntimeRegistryCredentials struct {
	repository *Repository
	vault      *credential.Vault
}

func NewRuntimeRegistryCredentials(r *Repository, vault *credential.Vault) *RuntimeRegistryCredentials {
	return &RuntimeRegistryCredentials{r, vault}
}

// Only a live job lease can authorize decryption. The image and binding are
// reconstructed from stored immutable versions, never supplied by an HTTP client.
func (s *RuntimeRegistryCredentials) load(ctx context.Context, lease func(*Repository) *gorm.DB, version func(*Repository) (devenvironment.Version, error)) (result workspaceruntime.RegistryCredential, err error) {
	deny := func() error { return workspaceruntime.Fail("REGISTRY_CREDENTIAL_UNAVAILABLE") }
	if s.vault == nil {
		return result, deny()
	}
	err = s.repository.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		r := NewRepository(tx)
		query := lease(r)
		if tx.Dialector.Name() != "sqlite" {
			query = query.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		var event outboxRow
		if err := query.First(&event).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return deny()
			}
			return err
		}
		v, err := version(r)
		if err != nil {
			return err
		}
		if v.RegistryCredentialID == nil {
			return deny()
		}
		env, err := r.FindDevelopmentEnvironment(ctx, v.EnvironmentID)
		if err != nil {
			return err
		}
		if env.Scope != devenvironment.ScopeUser || env.TeamID == nil {
			return deny()
		}
		m, err := r.FindUsableRegistryCredential(ctx, *env.TeamID, *v.RegistryCredentialID, v.ImageReference, time.Now().UTC())
		if errors.Is(err, credential.ErrNotFound) {
			return deny()
		}
		if err != nil {
			return err
		}
		var row credentialRow
		query = tx.Where("id = ? AND status = 'active'", m.ID.String())
		if tx.Dialector.Name() != "sqlite" {
			query = query.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		if err := query.First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return deny()
			}
			return err
		}
		secret, err := s.vault.Open(m, credential.Envelope{KeyID: row.KeyID, Ciphertext: row.Ciphertext})
		if err != nil {
			return deny()
		}
		result = workspaceruntime.RegistryCredential{Username: m.Username, Endpoint: m.Endpoint, Secret: secret}
		return nil
	})
	if err != nil {
		clear(result.Secret)
		return workspaceruntime.RegistryCredential{}, err
	}
	return result, nil
}

func (s *RuntimeRegistryCredentials) LoadWorkspace(ctx context.Context, c workspaceruntime.Claim) (workspaceruntime.RegistryCredential, error) {
	event, state := outbox.EventWorkspaceRequested, workspace.StatusProvisioning
	if c.Action == workspace.ActionResume {
		event, state = outbox.EventWorkspaceResumeRequested, workspace.StatusResuming
	} else if c.Action != "" && c.Action != workspace.ActionCreate {
		return workspaceruntime.RegistryCredential{}, workspaceruntime.Fail("REGISTRY_CREDENTIAL_UNAVAILABLE")
	}
	return s.load(ctx, func(r *Repository) *gorm.DB {
		return r.runtimeLease(ctx, c, time.Now().UTC()).Where("event_type = ?", event)
	}, func(r *Repository) (devenvironment.Version, error) {
		in, err := r.LoadWorkspaceRuntime(ctx, c)
		if err != nil {
			return devenvironment.Version{}, err
		}
		w := in.Workspace
		if w.Status != state || w.EnvironmentVersionID == nil {
			return devenvironment.Version{}, workspaceruntime.Fail("REGISTRY_CREDENTIAL_UNAVAILABLE")
		}
		v, err := r.FindDevelopmentEnvironmentVersion(ctx, *w.EnvironmentVersionID)
		if err != nil {
			return v, err
		}
		env, err := r.FindDevelopmentEnvironment(ctx, v.EnvironmentID)
		if err == nil && !env.VisibleTo(w.TeamID) {
			err = workspaceruntime.Fail("REGISTRY_CREDENTIAL_UNAVAILABLE")
		}
		return v, err
	})
}

func (s *RuntimeRegistryCredentials) LoadCheck(ctx context.Context, c environmentcheck.Claim) (workspaceruntime.RegistryCredential, error) {
	return s.load(ctx, func(r *Repository) *gorm.DB {
		return r.environmentCheckLease(ctx, c, time.Now().UTC())
	}, func(r *Repository) (devenvironment.Version, error) {
		in, err := r.LoadEnvironmentCheck(ctx, c)
		if err != nil {
			var failure *environmentcheck.Failure
			if errors.As(err, &failure) {
				err = workspaceruntime.Fail("REGISTRY_CREDENTIAL_UNAVAILABLE")
			}
		}
		return in.Version, err
	})
}

func (s *RuntimeRegistryCredentials) LoadBuild(ctx context.Context, c environmentbuild.Claim) (workspaceruntime.RegistryCredential, error) {
	return s.load(ctx, func(r *Repository) *gorm.DB {
		return r.environmentBuildLease(ctx, c, time.Now().UTC())
	}, func(r *Repository) (devenvironment.Version, error) {
		in, err := r.LoadEnvironmentBuild(ctx, c)
		if err != nil {
			var failure *environmentbuild.Failure
			if errors.As(err, &failure) {
				err = workspaceruntime.Fail("REGISTRY_CREDENTIAL_UNAVAILABLE")
			}
		}
		return in.Source, err
	})
}

func (s *RuntimeRegistryCredentials) LoadPublish(ctx context.Context, c environmentbuild.Claim) (workspaceruntime.RegistryCredential, error) {
	return s.load(ctx, func(r *Repository) *gorm.DB {
		return r.environmentBuildLease(ctx, c, time.Now().UTC())
	}, func(r *Repository) (devenvironment.Version, error) {
		in, err := r.LoadEnvironmentBuild(ctx, c)
		if err != nil {
			var failure *environmentbuild.Failure
			if errors.As(err, &failure) {
				err = workspaceruntime.Fail("REGISTRY_CREDENTIAL_UNAVAILABLE")
			}
		}
		return devenvironment.Version{EnvironmentID: in.Build.EnvironmentID, Configuration: devenvironment.Configuration{
			RegistryCredentialID: in.Build.PublishCredentialID, ImageReference: in.Build.RegistryPrefix + "/output",
		}}, err
	})
}
