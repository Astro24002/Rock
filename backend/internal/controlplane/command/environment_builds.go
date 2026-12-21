package command

import (
	"context"
	"errors"
	"strings"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"rock/internal/controlplane/devenvironment"
	"rock/internal/controlplane/environmentbuild"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/outbox"
	"rock/internal/controlplane/persistence"
)

type BuildEnvironmentVersion struct {
	PublishCredentialID *uuid.UUID `json:"publish_credential_id,omitempty"`
	TeamID              uuid.UUID  `json:"team_id"`
	EnvironmentID       uuid.UUID  `json:"environment_id"`
	SourceVersionID     uuid.UUID  `json:"source_version_id"`
	Name                string     `json:"name"`
	Script              string     `json:"script"`
}

func (c *BuildEnvironmentVersion) Normalize() error {
	if c.PublishCredentialID != nil && (*c.PublishCredentialID == uuid.Nil || c.TeamID == uuid.Nil) {
		return ErrInvalidCommand
	}
	c.Name = strings.ToLower(strings.TrimSpace(c.Name))
	c.Script = strings.TrimSpace(strings.ReplaceAll(c.Script, "\r\n", "\n"))
	if c.EnvironmentID == uuid.Nil || c.SourceVersionID == uuid.Nil || !devenvironment.ValidVersionName(c.Name) || !environmentbuild.ValidScript(c.Script) {
		return ErrInvalidCommand
	}
	return nil
}

type environmentBuildCommandStore interface {
	CreateEnvironmentBuild(context.Context, environmentbuild.Build) error
}

func (s *Service) WithEnvironmentRegistryPrefix(prefix string) *Service {
	s.environmentRegistryPrefix = prefix
	return s
}

func (s *Service) BuildEnvironmentVersion(ctx context.Context, actor Actor, key string, input BuildEnvironmentVersion) (operation.Operation, error) {
	if err := requireKey(key); err != nil {
		return operation.Operation{}, err
	}
	if err := input.Normalize(); err != nil {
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
	op := newOperation(actor, operation.TypeEnvironmentVersionBuild, key, payload, hash, nil, nil, now)
	return s.store.RunCommand(ctx, op, func(tx persistence.CommandStore) error {
		admin, err := prepareEnvironmentCommand(ctx, tx, actor, input.TeamID, op.ID, now)
		if err != nil {
			return err
		}
		store, ok := tx.(developmentEnvironmentCommandStore)
		if !ok {
			return errors.New("environment store unavailable")
		}
		env, err := store.FindDevelopmentEnvironment(ctx, input.EnvironmentID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return expected(CodeDevelopmentEnvironmentNotFound, ErrDevelopmentEnvironmentNotFound)
		}
		if err != nil {
			return err
		}
		if (input.TeamID == uuid.Nil && env.Scope != devenvironment.ScopePlatform) || (input.TeamID != uuid.Nil && (env.TeamID == nil || *env.TeamID != input.TeamID)) {
			return expected(CodeDevelopmentEnvironmentNotFound, ErrDevelopmentEnvironmentNotFound)
		}
		if !admin && (env.OwnerUserID == nil || *env.OwnerUserID != actor.UserID) {
			return expected(CodeDevelopmentEnvironmentOwnerRequired, ErrDevelopmentEnvironmentOwnerRequired)
		}
		if input.TeamID != uuid.Nil {
			if input.PublishCredentialID != nil {
				if !environmentbuild.ValidRegistryPrefix(s.environmentRegistryPrefix) {
					return ErrInvalidCommand
				}
				cfg := devenvironment.Configuration{RegistryCredentialID: input.PublishCredentialID, ImageReference: s.environmentRegistryPrefix + "/output"}
				if err := requireRegistryCredential(ctx, tx, input.TeamID, cfg, &actor.UserID, now); err != nil {
					return err
				}
			}
			_, err = resolveEnvironmentVersion(ctx, tx, input.TeamID, input.SourceVersionID, now)
			return err
		}
		source, err := store.FindDevelopmentEnvironmentVersion(ctx, input.SourceVersionID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return expected(CodeDevelopmentEnvironmentVersionNotFound, ErrDevelopmentEnvironmentVersionNotFound)
		}
		if err != nil {
			return err
		}
		base, err := store.FindDevelopmentEnvironment(ctx, source.EnvironmentID)
		if err != nil {
			return err
		}
		if base.Scope != devenvironment.ScopePlatform {
			return expected(CodeDevelopmentEnvironmentVersionNotFound, ErrDevelopmentEnvironmentVersionNotFound)
		}
		return nil
	}, func(tx persistence.CommandStore) error {
		store, ok := tx.(environmentBuildCommandStore)
		if !ok {
			return errors.New("environment build store unavailable")
		}
		value := environmentbuild.Build{ID: op.ID, EnvironmentID: input.EnvironmentID, SourceVersionID: input.SourceVersionID, VersionID: uuid.New(), Name: input.Name, Script: input.Script, RequestedByUserID: actor.UserID, Status: "pending", Phase: "queued", CreatedAt: now, UpdatedAt: now}
		value.PublishCredentialID = input.PublishCredentialID
		value.RegistryPrefix = s.environmentRegistryPrefix
		if err := store.CreateEnvironmentBuild(ctx, value); err != nil {
			if errors.Is(err, environmentbuild.ErrInProgress) {
				return expected("ENVIRONMENT_BUILD_IN_PROGRESS", err)
			}
			if errors.Is(err, persistence.ErrDevelopmentEnvironmentVersionExists) {
				return expected(CodeDevelopmentEnvironmentVersionExists, err)
			}
			return err
		}
		if err := tx.CreateOutbox(ctx, newOutbox(op.ID, outbox.EventEnvironmentBuildRequested, outbox.AggregateTypeEnvironmentBuild, value.ID, now)); err != nil {
			return err
		}
		return tx.UpdateOperationStatus(ctx, op.ID, operation.StatusSucceeded, "", now)
	})
}
