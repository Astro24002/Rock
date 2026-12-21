package command

import (
	"context"
	"time"

	"github.com/google/uuid"
	"rock/internal/controlplane/delivery"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/persistence"
)

type ConfigureBinding struct {
	TeamID    uuid.UUID `json:"team_id"`
	BindingID uuid.UUID `json:"binding_id"`
	delivery.Setup
}

func (s *Service) ConfigureBinding(ctx context.Context, actor Actor, key string, input ConfigureBinding, identity delivery.Identity) (operation.Operation, error) {
	if requireKey(key) != nil {
		return operation.Operation{}, ErrIdempotencyKeyRequired
	}
	if input.TeamID == uuid.Nil || input.ApplicationID == uuid.Nil || input.TargetID == uuid.Nil || input.EnvironmentID == uuid.Nil || input.TargetVersion < 1 || input.AppVersion < 1 || input.ExpectedVersion < 0 || !input.Resources.Valid() {
		return operation.Operation{}, delivery.ErrInvalid
	}
	if err := s.authorizeEnvironmentCommand(ctx, actor, input.TeamID); err != nil {
		return operation.Operation{}, err
	}
	payload, hash, err := payloadAndHash(input)
	if err != nil {
		return operation.Operation{}, delivery.ErrInvalid
	}
	now := s.clock.Now().UTC()
	op := newOperation(actor, operation.TypeBindingConfigure, key, payload, hash, nil, nil, now)
	return s.store.RunCommand(ctx, op, func(tx persistence.CommandStore) error {
		admin, err := prepareCredentialCommand(ctx, tx, actor, input.TeamID, op.ID, now)
		if err != nil {
			return err
		}
		if !admin {
			return delivery.ErrProtected
		}
		return nil
	}, func(tx persistence.CommandStore) error {
		store := tx.(interface {
			ConfigureBinding(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, delivery.Setup, delivery.Identity, time.Time) error
		})
		if err := store.ConfigureBinding(ctx, op.ID, input.TeamID, input.BindingID, input.Setup, identity, now); err != nil {
			return err
		}
		return tx.UpdateOperationStatus(ctx, op.ID, operation.StatusSucceeded, "", now)
	})
}
