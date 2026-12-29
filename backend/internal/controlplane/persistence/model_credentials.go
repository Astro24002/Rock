package persistence

import (
	"context"
	"errors"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"rock/internal/controlplane/aimodel"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/devenvironment"
	"rock/internal/controlplane/outbox"
	"rock/internal/controlplane/workspaceruntime"
	"time"
)

type ModelCredentials struct {
	repository *Repository
	vault      *credential.Vault
}

func NewModelCredentials(r *Repository, v *credential.Vault) *ModelCredentials {
	return &ModelCredentials{r, v}
}
func (s *ModelCredentials) load(ctx context.Context, lease func(*Repository) *gorm.DB, configuration func(*Repository) (aimodel.Configuration, error)) (config aimodel.Configuration, secret []byte, err error) {
	deny := func() error { return aimodel.Fail("MODEL_CREDENTIAL_UNAVAILABLE") }
	if s.vault == nil {
		return config, nil, deny()
	}
	err = s.repository.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		r := NewRepository(tx)
		q := lease(r)
		if tx.Dialector.Name() != "sqlite" {
			q = q.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		var event outboxRow
		if err := q.First(&event).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return deny()
			}
			return err
		}
		var e error
		if config, e = configuration(r); e != nil {
			return e
		}
		p, b := config.Provider, config.Binding
		m, e := r.FindUsableModelCredential(ctx, b.TeamID, p.CredentialID, b.OwnerUserID, time.Now().UTC())
		if e != nil || m.Endpoint != p.Endpoint {
			return deny()
		}
		var row credentialRow
		q = tx.Where("id = ? AND status = 'active'", m.ID.String())
		if tx.Dialector.Name() != "sqlite" {
			q = q.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		if e = q.First(&row).Error; e != nil {
			return deny()
		}
		secret, e = s.vault.Open(m, credential.Envelope{KeyID: row.KeyID, Ciphertext: row.Ciphertext})
		if e != nil {
			return deny()
		}
		return nil
	})
	if err != nil {
		clear(secret)
		return aimodel.Configuration{}, nil, err
	}
	return
}
func (s *ModelCredentials) LoadModelCheck(ctx context.Context, c aimodel.Claim) (aimodel.Configuration, []byte, error) {
	return s.load(ctx, func(r *Repository) *gorm.DB { return r.modelCheckLease(ctx, c, time.Now().UTC()) }, func(r *Repository) (aimodel.Configuration, error) {
		in, err := r.LoadModelCheck(ctx, c)
		return in.Configuration, err
	})
}
func (s *ModelCredentials) LoadModelWorkspace(ctx context.Context, c workspaceruntime.Claim) (aimodel.Configuration, []byte, error) {
	return s.load(ctx, func(r *Repository) *gorm.DB {
		return r.runtimeLease(ctx, c, time.Now().UTC()).Where("event_type IN (?, ?)", outbox.EventWorkspaceRequested, outbox.EventWorkspaceResumeRequested)
	}, func(r *Repository) (config aimodel.Configuration, err error) {
		in, err := r.LoadWorkspaceRuntime(ctx, c)
		if err != nil {
			return config, err
		}
		w := in.Workspace
		if w.ModelBindingID == nil || w.EnvironmentVersionID == nil {
			return config, aimodel.Fail("MODEL_CREDENTIAL_UNAVAILABLE")
		}
		if err = r.RequireVerifiedModelBinding(ctx, w.TeamID, *w.ModelBindingID, w.OwnerUserID, *w.EnvironmentVersionID, time.Now().UTC()); err != nil {
			return config, aimodel.Fail("MODEL_CREDENTIAL_UNAVAILABLE")
		}
		if config.Binding, err = r.FindModelBinding(ctx, w.TeamID, *w.ModelBindingID, w.OwnerUserID); err != nil {
			return
		}
		config.Provider, err = r.FindModelProvider(ctx, w.TeamID, config.Binding.ProviderID, w.OwnerUserID)
		return
	})
}
func (s *RuntimeRegistryCredentials) LoadModelImage(ctx context.Context, c aimodel.Claim) (workspaceruntime.RegistryCredential, error) {
	return s.load(ctx, func(r *Repository) *gorm.DB { return r.modelCheckLease(ctx, c, time.Now().UTC()) }, func(r *Repository) (devenvironment.Version, error) {
		in, err := r.LoadModelCheck(ctx, c)
		return in.Version, err
	})
}
