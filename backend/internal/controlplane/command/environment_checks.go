package command

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"rock/internal/controlplane/devenvironment"
	"rock/internal/controlplane/environmentcheck"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/outbox"
	"rock/internal/controlplane/persistence"
)

type CheckEnvironmentVersion struct {
	TeamID    uuid.UUID `json:"team_id"`
	VersionID uuid.UUID `json:"version_id"`
}

func (c CheckEnvironmentVersion) Validate() error {
	if c.VersionID == uuid.Nil {
		return ErrInvalidCommand
	}
	return nil
}

type environmentCheckCommandStore interface {
	CreateEnvironmentCheck(context.Context, environmentcheck.Check) error
}

func (s *Service) CheckEnvironmentVersion(ctx context.Context, actor Actor, key string, input CheckEnvironmentVersion) (operation.Operation, error) {
	if err := requireKey(key); err != nil {
		return operation.Operation{}, err
	}
	if err := input.Validate(); err != nil {
		return operation.Operation{}, err
	}
	if err := s.authorizeEnvironmentCommand(ctx, actor, input.TeamID); err != nil {
		return operation.Operation{}, err
	}
	payload, hash, err := payloadAndHash(input)
	if err != nil {
		return operation.Operation{}, ErrInvalidCommand
	}
	now := s.clock.Now().UTC()
	op := newOperation(actor, operation.TypeEnvironmentVersionCheck, key, payload, hash, nil, nil, now)
	var version devenvironment.Version
	return s.store.RunCommand(ctx, op, func(tx persistence.CommandStore) error {
		admin, err := prepareEnvironmentCommand(ctx, tx, actor, input.TeamID, op.ID, now)
		if err != nil {
			return err
		}
		store, ok := tx.(developmentEnvironmentCommandStore)
		if !ok {
			return errors.New("environment store unavailable")
		}
		version, err = store.FindDevelopmentEnvironmentVersion(ctx, input.VersionID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return expected(CodeDevelopmentEnvironmentVersionNotFound, ErrDevelopmentEnvironmentVersionNotFound)
		}
		if err != nil {
			return err
		}
		env, err := store.FindDevelopmentEnvironment(ctx, version.EnvironmentID)
		if err != nil {
			return err
		}
		if (input.TeamID == uuid.Nil && env.Scope != devenvironment.ScopePlatform) || (input.TeamID != uuid.Nil && (env.Scope != devenvironment.ScopeUser || env.TeamID == nil || *env.TeamID != input.TeamID)) {
			return expected(CodeDevelopmentEnvironmentVersionNotFound, ErrDevelopmentEnvironmentVersionNotFound)
		}
		if !admin && (env.OwnerUserID == nil || *env.OwnerUserID != actor.UserID) {
			return expected(CodeDevelopmentEnvironmentOwnerRequired, ErrDevelopmentEnvironmentOwnerRequired)
		}
		return requireRegistryCredential(ctx, tx, input.TeamID, version.Configuration, nil, now)
	}, func(tx persistence.CommandStore) error {
		store, ok := tx.(environmentCheckCommandStore)
		if !ok {
			return errors.New("environment check store unavailable")
		}
		value := environmentcheck.Check{ID: op.ID, VersionID: version.ID, RequestedByUserID: actor.UserID, ImageReference: version.ImageReference, Status: "pending", Phase: "queued", CreatedAt: now, UpdatedAt: now}
		if err := store.CreateEnvironmentCheck(ctx, value); err != nil {
			if errors.Is(err, environmentcheck.ErrInProgress) {
				return expected("ENVIRONMENT_CHECK_IN_PROGRESS", err)
			}
			return err
		}
		if err := tx.CreateOutbox(ctx, newOutbox(op.ID, outbox.EventEnvironmentCheckRequested, outbox.AggregateTypeEnvironmentCheck, value.ID, now)); err != nil {
			return err
		}
		return tx.UpdateOperationStatus(ctx, op.ID, operation.StatusSucceeded, "", now)
	})
}
