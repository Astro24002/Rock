package command

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"gorm.io/gorm"

	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/outbox"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/project"
)

var (
	ErrProjectNotFound                   = errors.New("project not found")
	ErrProjectDefaultEnvironmentRequired = errors.New("project default environment is required")
)

const (
	CodeProjectNotFound                   = "PROJECT_NOT_FOUND"
	CodeProjectDefaultEnvironmentRequired = "PROJECT_DEFAULT_ENVIRONMENT_REQUIRED"
)

type UpdateProjectDefaultEnvironment struct {
	TeamID               uuid.UUID  `json:"team_id"`
	ProjectID            uuid.UUID  `json:"project_id"`
	ExpectedVersion      int        `json:"expected_version"`
	EnvironmentVersionID *uuid.UUID `json:"environment_version_id"`
}

func (c UpdateProjectDefaultEnvironment) Validate() error {
	if c.TeamID == uuid.Nil || c.ProjectID == uuid.Nil || c.ExpectedVersion <= 0 || (c.EnvironmentVersionID != nil && *c.EnvironmentVersionID == uuid.Nil) {
		return ErrInvalidCommand
	}
	return nil
}

type projectConfigurationStore interface {
	persistence.ProjectCommandStore
	FindProject(context.Context, uuid.UUID) (project.Project, error)
}

func (s *Service) UpdateProjectDefaultEnvironment(ctx context.Context, actor Actor, key string, input UpdateProjectDefaultEnvironment) (operation.Operation, error) {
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
	op := newOperation(actor, operation.TypeProjectDefaultEnvironmentUpdate, key, payload, hash, nil, nil, now)
	return s.store.RunCommand(ctx, op, func(tx persistence.CommandStore) error {
		_, err := prepareEnvironmentCommand(ctx, tx, actor, input.TeamID, op.ID, now)
		if err != nil {
			return err
		}

		store, ok := tx.(projectConfigurationStore)
		if !ok {
			return errors.New("project configuration store unavailable")
		}
		value, err := store.FindProject(ctx, input.ProjectID)
		if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && (value.TeamID != input.TeamID || value.Status != project.StatusActive)) {
			return expected(CodeProjectNotFound, ErrProjectNotFound)
		}
		if err != nil {
			return err
		}
		if input.EnvironmentVersionID != nil {
			_, err = resolveEnvironmentVersion(ctx, tx, input.TeamID, *input.EnvironmentVersionID, now)
		}
		return err
	}, func(tx persistence.CommandStore) error {
		store, ok := tx.(projectConfigurationStore)
		if !ok {
			return errors.New("project configuration store unavailable")
		}
		if _, err := store.UpdateProjectDefaultEnvironment(ctx, input.ProjectID, input.ExpectedVersion, input.EnvironmentVersionID, now); err != nil {
			if errors.Is(err, persistence.ErrProjectConfigVersionConflict) {
				return expected(CodeConcurrentModification, ErrConcurrentModification)
			}
			return err
		}
		if err := tx.CreateOutbox(ctx, newOutbox(op.ID, outbox.EventProjectDefaultEnvironmentUpdated, outbox.AggregateTypeProject, input.ProjectID, now)); err != nil {
			return err
		}
		return tx.UpdateOperationStatus(ctx, op.ID, operation.StatusSucceeded, "", now)
	})
}
