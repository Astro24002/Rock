package command

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/devenvironment"
	"rock/internal/controlplane/persistence"
)

type registryCredentialStore interface {
	FindUsableRegistryCredential(context.Context, uuid.UUID, uuid.UUID, string, time.Time) (credential.Metadata, error)
}

func requireRegistryCredential(ctx context.Context, tx persistence.CommandStore, teamID uuid.UUID, cfg devenvironment.Configuration, owner *uuid.UUID, now time.Time) error {
	if cfg.RegistryCredentialID == nil {
		return nil
	}
	store, ok := tx.(registryCredentialStore)
	if !ok {
		return errors.New("registry credential store unavailable")
	}
	m, err := store.FindUsableRegistryCredential(ctx, teamID, *cfg.RegistryCredentialID, cfg.ImageReference, now)
	if errors.Is(err, credential.ErrNotFound) || (err == nil && owner != nil && m.OwnerUserID != *owner) {
		return expected("CREDENTIAL_NOT_FOUND", credential.ErrNotFound)
	}
	return err
}
