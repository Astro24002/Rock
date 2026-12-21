package command

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/outbox"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/scope"
	"rock/internal/controlplane/sshkey"
)

type RegisterSSHKey struct {
	Name      string `json:"name"`
	PublicKey string `json:"public_key"`
}

func (c *RegisterSSHKey) Normalize() error {
	c.Name = strings.TrimSpace(c.Name)
	key, _, err := sshkey.Normalize(c.PublicKey)
	if err != nil || c.Name == "" || len(c.Name) > 100 {
		return ErrInvalidCommand
	}
	c.PublicKey = key
	return nil
}

type RevokeSSHKey struct {
	KeyID uuid.UUID `json:"key_id"`
}
type sshKeyCommandStore interface {
	CreateSSHKey(context.Context, sshkey.Key) error
	RevokeSSHKey(context.Context, uuid.UUID, uuid.UUID, time.Time) error
}

func (s *Service) RegisterSSHKey(ctx context.Context, actor Actor, key string, input RegisterSSHKey) (operation.Operation, error) {
	if err := input.Normalize(); err != nil {
		return operation.Operation{}, err
	}
	return s.sshKeyCommand(ctx, actor, key, input, operation.TypeSSHKeyRegister, func(tx persistence.CommandStore, op operation.Operation) error {
		store, ok := tx.(sshKeyCommandStore)
		if !ok {
			return errors.New("SSH key store unavailable")
		}
		_, fingerprint, _ := sshkey.Normalize(input.PublicKey)
		value := sshkey.Key{ID: uuid.New(), UserID: actor.UserID, Name: input.Name, PublicKey: input.PublicKey, Fingerprint: fingerprint, CreatedAt: op.CreatedAt}
		if err := store.CreateSSHKey(ctx, value); err != nil {
			if errors.Is(err, persistence.ErrSSHKeyExists) {
				return expected("SSH_KEY_ALREADY_EXISTS", err)
			}
			return err
		}
		return tx.CreateOutbox(ctx, newOutbox(op.ID, outbox.EventSSHKeyRegistered, outbox.AggregateTypeSSHKey, value.ID, op.CreatedAt))
	})
}
func (s *Service) RevokeSSHKey(ctx context.Context, actor Actor, key string, input RevokeSSHKey) (operation.Operation, error) {
	if input.KeyID == uuid.Nil {
		return operation.Operation{}, ErrInvalidCommand
	}
	return s.sshKeyCommand(ctx, actor, key, input, operation.TypeSSHKeyRevoke, func(tx persistence.CommandStore, op operation.Operation) error {
		store, ok := tx.(sshKeyCommandStore)
		if !ok {
			return errors.New("SSH key store unavailable")
		}
		if err := store.RevokeSSHKey(ctx, actor.UserID, input.KeyID, op.CreatedAt); err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return expected("SSH_KEY_NOT_FOUND", err)
			}
			return err
		}
		return tx.CreateOutbox(ctx, newOutbox(op.ID, outbox.EventSSHKeyRevoked, outbox.AggregateTypeSSHKey, input.KeyID, op.CreatedAt))
	})
}
func (s *Service) sshKeyCommand(ctx context.Context, actor Actor, key string, input any, kind operation.Type, mutate func(persistence.CommandStore, operation.Operation) error) (operation.Operation, error) {
	if err := requireKey(key); err != nil {
		return operation.Operation{}, err
	}
	payload, hash, err := payloadAndHash(input)
	if err != nil {
		return operation.Operation{}, ErrInvalidCommand
	}
	actor.Scope.ScopeType = scope.ScopePlatform
	op := newOperation(actor, kind, key, payload, hash, nil, &actor.UserID, s.clock.Now().UTC())
	return s.store.RunCommand(ctx, op, func(tx persistence.CommandStore) error {
		user, err := tx.FindUser(ctx, actor.UserID)
		if err != nil {
			return err
		}
		if !user.IsActive() {
			return identity.ErrInactive
		}
		return nil
	}, func(tx persistence.CommandStore) error {
		if err := mutate(tx, op); err != nil {
			return err
		}
		return tx.UpdateOperationStatus(ctx, op.ID, operation.StatusSucceeded, "", op.CreatedAt)
	})
}
