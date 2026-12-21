package command

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
	"rock/internal/controlplane/application"
	"rock/internal/controlplane/authorization"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/persistence"
)

type SaveApplication struct {
	TeamID          uuid.UUID               `json:"team_id"`
	ApplicationID   uuid.UUID               `json:"application_id"`
	Slug            string                  `json:"slug"`
	Name            string                  `json:"name"`
	ExpectedVersion int                     `json:"expected_version"`
	Archived        bool                    `json:"archived"`
	Components      []application.Component `json:"components"`
}

type CreateRelease struct {
	TeamID        uuid.UUID               `json:"team_id"`
	ApplicationID uuid.UUID               `json:"application_id"`
	Version       int                     `json:"application_version"`
	Baseline      int                     `json:"baseline"`
	Changes       []application.Selection `json:"changes"`
}

func (s *Service) CreateRelease(ctx context.Context, actor Actor, key string, input CreateRelease) (operation.Operation, error) {
	if requireKey(key) != nil {
		return operation.Operation{}, ErrIdempotencyKeyRequired
	}
	if input.TeamID == uuid.Nil || input.ApplicationID == uuid.Nil || input.Version < 1 || input.Baseline < 0 {
		return operation.Operation{}, application.ErrInvalid
	}
	if err := s.authorizeDelivery(ctx, actor, input.TeamID); err != nil {
		return operation.Operation{}, err
	}
	payload, hash, err := payloadAndHash(input)
	if err != nil {
		return operation.Operation{}, application.ErrInvalid
	}
	now := s.clock.Now().UTC()
	op := newOperation(actor, operation.TypeReleaseCreate, key, payload, hash, nil, nil, now)
	return s.store.RunCommand(ctx, op, func(tx persistence.CommandStore) error {
		_, err := prepareDelivery(ctx, tx, actor, input.TeamID, op.ID, now)
		return err
	}, func(tx persistence.CommandStore) error {
		store := tx.(interface {
			CreateRelease(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, uuid.UUID, int, int, []application.Selection, time.Time) error
		})
		if err := store.CreateRelease(ctx, op.ID, input.TeamID, input.ApplicationID, actor.UserID, input.Version, input.Baseline, input.Changes, now); err != nil {
			return err
		}
		return tx.UpdateOperationStatus(ctx, op.ID, operation.StatusSucceeded, "", now)
	})
}

func (s *Service) SaveApplication(ctx context.Context, actor Actor, key string, input SaveApplication) (operation.Operation, error) {
	if requireKey(key) != nil {
		return operation.Operation{}, ErrIdempotencyKeyRequired
	}
	creating := input.ApplicationID == uuid.Nil
	input.Name = strings.TrimSpace(input.Name)
	if input.TeamID == uuid.Nil || input.ExpectedVersion < 0 || creating != (input.ExpectedVersion == 0) || creating != (input.Slug != "") || input.Archived && (creating || len(input.Components) > 0 || input.Name != "") {
		return operation.Operation{}, application.ErrInvalid
	}
	if err := s.authorizeEnvironmentCommand(ctx, actor, input.TeamID); err != nil {
		return operation.Operation{}, err
	}
	payload, hash, err := payloadAndHash(input)
	if err != nil {
		return operation.Operation{}, application.ErrInvalid
	}
	now := s.clock.Now().UTC()
	op := newOperation(actor, operation.TypeApplicationSave, key, payload, hash, nil, nil, now)
	a := application.Application{TeamID: input.TeamID, ID: input.ApplicationID, Name: input.Name, Slug: input.Slug, Version: input.ExpectedVersion + 1, Archived: input.Archived, Components: input.Components, CreatedAt: now}
	if creating {
		a.ID = op.ID
	}
	return s.store.RunCommand(ctx, op, func(tx persistence.CommandStore) error {
		admin, err := prepareCredentialCommand(ctx, tx, actor, input.TeamID, op.ID, now)
		if err == nil && input.Archived && !admin {
			return authorization.ErrTeamAdminRequired
		}
		return err
	}, func(tx persistence.CommandStore) error {
		store := tx.(interface {
			SaveApplication(context.Context, uuid.UUID, application.Application) error
		})
		if err := store.SaveApplication(ctx, op.ID, a); err != nil {
			return err
		}
		return tx.UpdateOperationStatus(ctx, op.ID, operation.StatusSucceeded, "", now)
	})
}
