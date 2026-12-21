package command

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/deploymentkey"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/outbox"
	"rock/internal/controlplane/persistence"
)

var ErrDeploymentKeyNotFound = errors.New("deployment key not found or already revoked")

type GenerateDeploymentKey struct {
	Name string `json:"name"`
}
type RevokeDeploymentKey struct {
	KeyID uuid.UUID `json:"key_id"`
}
type deploymentKeyStore interface {
	CreateDeploymentKey(context.Context, deploymentkey.Key, uuid.UUID, credential.Envelope) error
	RevokeDeploymentKey(context.Context, uuid.UUID, time.Time) error
}

func (s *Service) GenerateDeploymentKey(ctx context.Context, actor Actor, key string, input GenerateDeploymentKey) (operation.Operation, error) {
	if err := requireKey(key); err != nil {
		return operation.Operation{}, err
	}
	input.Name = strings.TrimSpace(input.Name)
	if input.Name == "" || len(input.Name) > 100 || strings.IndexFunc(input.Name, unicode.IsControl) >= 0 {
		return operation.Operation{}, ErrInvalidCommand
	}
	if err := s.authorizer.RequirePlatformAdmin(ctx, actor); err != nil {
		return operation.Operation{}, err
	}
	if s.credentialVault == nil {
		return operation.Operation{}, credential.ErrUnavailable
	}
	payload, hash, err := payloadAndHash(input)
	if err != nil {
		return operation.Operation{}, err
	}
	now := s.clock.Now().UTC()
	op := newOperation(actor, operation.TypeDeploymentKeyCreate, key, payload, hash, nil, nil, now)
	return s.store.RunCommand(ctx, op, func(tx persistence.CommandStore) error { return prepareDeploymentKey(ctx, tx, actor, op.ID, now) }, func(tx persistence.CommandStore) error {
		store, ok := tx.(deploymentKeyStore)
		if !ok {
			return errors.New("deployment key store unavailable")
		}
		value, seed, err := deploymentkey.Generate(op.ID, input.Name, now)
		if err != nil {
			return err
		}
		defer clear(seed)
		envelope, err := s.credentialVault.SealDeploymentKey(value.ID, value.PublicKey, seed)
		if err != nil {
			return err
		}
		if err := store.CreateDeploymentKey(ctx, value, actor.UserID, envelope); err != nil {
			return err
		}
		if err := tx.CreateOutbox(ctx, newOutbox(op.ID, outbox.EventDeploymentKeyCreated, outbox.AggregateTypeDeploymentKey, value.ID, now)); err != nil {
			return err
		}
		return tx.UpdateOperationStatus(ctx, op.ID, operation.StatusSucceeded, "", now)
	})
}

func (s *Service) RevokeDeploymentKey(ctx context.Context, actor Actor, key string, input RevokeDeploymentKey) (operation.Operation, error) {
	if err := requireKey(key); err != nil {
		return operation.Operation{}, err
	}
	if input.KeyID == uuid.Nil {
		return operation.Operation{}, ErrInvalidCommand
	}
	if err := s.authorizer.RequirePlatformAdmin(ctx, actor); err != nil {
		return operation.Operation{}, err
	}
	payload, hash, err := payloadAndHash(input)
	if err != nil {
		return operation.Operation{}, err
	}
	now := s.clock.Now().UTC()
	op := newOperation(actor, operation.TypeDeploymentKeyRevoke, key, payload, hash, nil, nil, now)
	return s.store.RunCommand(ctx, op, func(tx persistence.CommandStore) error { return prepareDeploymentKey(ctx, tx, actor, op.ID, now) }, func(tx persistence.CommandStore) error {
		store, ok := tx.(deploymentKeyStore)
		if !ok {
			return errors.New("deployment key store unavailable")
		}
		if err := store.RevokeDeploymentKey(ctx, input.KeyID, now); err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return expected("DEPLOYMENT_KEY_NOT_FOUND", ErrDeploymentKeyNotFound)
			}
			return err
		}
		if err := tx.CreateOutbox(ctx, newOutbox(op.ID, outbox.EventDeploymentKeyRevoked, outbox.AggregateTypeDeploymentKey, input.KeyID, now)); err != nil {
			return err
		}
		return tx.UpdateOperationStatus(ctx, op.ID, operation.StatusSucceeded, "", now)
	})
}

func prepareDeploymentKey(ctx context.Context, tx persistence.CommandStore, actor Actor, opID uuid.UUID, now time.Time) error {
	user, err := tx.FindUser(ctx, actor.UserID)
	if err != nil {
		return err
	}
	if !user.IsActive() {
		return identity.ErrInactive
	}
	_, err = prepareEnvironmentCommand(ctx, tx, actor, uuid.Nil, opID, now)
	return err
}
