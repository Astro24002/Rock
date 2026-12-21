package command

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"rock/internal/controlplane/aimodel"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/outbox"
	"rock/internal/controlplane/persistence"
)

type CreateModelProvider struct {
	TeamID       uuid.UUID `json:"team_id"`
	Name         string    `json:"name"`
	Protocol     string    `json:"protocol"`
	AuthMode     string    `json:"auth_mode"`
	CredentialID uuid.UUID `json:"credential_id"`
}

func (c CreateModelProvider) Validate() error {
	if c.TeamID == uuid.Nil || c.CredentialID == uuid.Nil || !aimodel.ValidName(c.Name) || !aimodel.ValidProtocol(c.Protocol, c.AuthMode) {
		return ErrInvalidCommand
	}
	return nil
}

type CreateModelBinding struct {
	TeamID               uuid.UUID `json:"team_id"`
	ProviderID           uuid.UUID `json:"provider_id"`
	EnvironmentVersionID uuid.UUID `json:"environment_version_id"`
	Name                 string    `json:"name"`
	Tool                 string    `json:"tool"`
	ToolVersion          string    `json:"tool_version"`
	Model                string    `json:"model"`
}

func (c CreateModelBinding) binding() aimodel.Binding {
	return aimodel.Binding{ProviderID: c.ProviderID, EnvironmentVersionID: c.EnvironmentVersionID, Name: c.Name, Tool: c.Tool, ToolVersion: c.ToolVersion, Model: c.Model}
}
func (c CreateModelBinding) Validate() error {
	if c.TeamID == uuid.Nil || c.binding().Validate() != nil {
		return ErrInvalidCommand
	}
	return nil
}

type CheckModelBinding struct {
	TeamID              uuid.UUID `json:"team_id"`
	BindingID           uuid.UUID `json:"binding_id"`
	AuthorizeCredential bool      `json:"authorize_credential"`
}

func (c CheckModelBinding) Validate() error {
	if c.TeamID == uuid.Nil || c.BindingID == uuid.Nil || !c.AuthorizeCredential {
		return ErrInvalidCommand
	}
	return nil
}

type modelCommandStore interface {
	FindUsableModelCredential(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, time.Time) (credential.Metadata, error)
	FindModelProvider(context.Context, uuid.UUID, uuid.UUID, uuid.UUID) (aimodel.Provider, error)
	FindModelBinding(context.Context, uuid.UUID, uuid.UUID, uuid.UUID) (aimodel.Binding, error)
	CreateModelProvider(context.Context, aimodel.Provider) error
	CreateModelBinding(context.Context, aimodel.Binding) error
	CreateModelCheck(context.Context, aimodel.Check) error
}

func modelCommandError(err error) error {
	if errors.Is(err, aimodel.ErrUnverified) {
		return expected("MODEL_BINDING_UNVERIFIED", err)
	}
	if errors.Is(err, aimodel.ErrNotFound) || errors.Is(err, credential.ErrNotFound) {
		return expected("MODEL_CONFIGURATION_NOT_FOUND", aimodel.ErrNotFound)
	}
	if errors.Is(err, aimodel.ErrNameExists) {
		return expected("MODEL_NAME_EXISTS", err)
	}
	if errors.Is(err, aimodel.ErrInProgress) {
		return expected("MODEL_CHECK_IN_PROGRESS", err)
	}
	return err
}
func (s *Service) modelCommand(ctx context.Context, actor Actor, key string, input interface{ Validate() error }, teamID uuid.UUID, kind operation.Type, event outbox.EventType, aggregate outbox.AggregateType, prepare func(modelCommandStore, developmentEnvironmentCommandStore, uuid.UUID, time.Time) error, create func(modelCommandStore, uuid.UUID, time.Time) error) (operation.Operation, error) {
	if err := requireKey(key); err != nil {
		return operation.Operation{}, err
	}
	if err := input.Validate(); err != nil {
		return operation.Operation{}, err
	}
	if err := s.authorizeEnvironmentCommand(ctx, actor, teamID); err != nil {
		return operation.Operation{}, err
	}
	payload, hash, err := payloadAndHash(input)
	if err != nil {
		return operation.Operation{}, ErrInvalidCommand
	}
	now := s.clock.Now().UTC()
	op := newOperation(actor, kind, key, payload, hash, nil, nil, now)
	return s.store.RunCommand(ctx, op, func(tx persistence.CommandStore) error {
		if _, err := prepareCredentialCommand(ctx, tx, actor, teamID, op.ID, now); err != nil {
			return err
		}
		store, ok := tx.(modelCommandStore)
		if !ok {
			return errors.New("model store unavailable")
		}
		envs, ok := tx.(developmentEnvironmentCommandStore)
		if !ok {
			return errors.New("environment store unavailable")
		}
		return modelCommandError(prepare(store, envs, op.ID, now))
	}, func(tx persistence.CommandStore) error {
		if err := create(tx.(modelCommandStore), op.ID, now); err != nil {
			return modelCommandError(err)
		}
		if err := tx.CreateOutbox(ctx, newOutbox(op.ID, event, aggregate, op.ID, now)); err != nil {
			return err
		}
		return tx.UpdateOperationStatus(ctx, op.ID, operation.StatusSucceeded, "", now)
	})
}
func (s *Service) CreateModelProvider(ctx context.Context, actor Actor, key string, c CreateModelProvider) (operation.Operation, error) {
	var value aimodel.Provider
	return s.modelCommand(ctx, actor, key, c, c.TeamID, operation.TypeModelProviderCreate, outbox.EventModelProviderCreated, outbox.AggregateTypeModelProvider, func(store modelCommandStore, _ developmentEnvironmentCommandStore, id uuid.UUID, now time.Time) error {
		m, err := store.FindUsableModelCredential(ctx, c.TeamID, c.CredentialID, actor.UserID, now)
		if err != nil {
			return err
		}
		value = aimodel.Provider{ID: id, TeamID: c.TeamID, OwnerUserID: actor.UserID, Name: c.Name, Protocol: c.Protocol, AuthMode: c.AuthMode, Endpoint: m.Endpoint, CredentialID: m.ID, CreatedAt: now}
		return nil
	}, func(store modelCommandStore, _ uuid.UUID, _ time.Time) error {
		return store.CreateModelProvider(ctx, value)
	})
}
func (s *Service) CreateModelBinding(ctx context.Context, actor Actor, key string, c CreateModelBinding) (operation.Operation, error) {
	var value aimodel.Binding
	return s.modelCommand(ctx, actor, key, c, c.TeamID, operation.TypeModelBindingCreate, outbox.EventModelBindingCreated, outbox.AggregateTypeModelBinding, func(store modelCommandStore, envs developmentEnvironmentCommandStore, id uuid.UUID, now time.Time) error {
		p, err := store.FindModelProvider(ctx, c.TeamID, c.ProviderID, actor.UserID)
		if err != nil {
			return err
		}
		if _, err = store.FindUsableModelCredential(ctx, c.TeamID, p.CredentialID, actor.UserID, now); err != nil {
			return err
		}
		if !aimodel.Compatible(c.Tool, p.Protocol) {
			return ErrInvalidCommand
		}
		v, err := envs.FindDevelopmentEnvironmentVersion(ctx, c.EnvironmentVersionID)
		if err != nil {
			return aimodel.ErrNotFound
		}
		e, err := envs.FindDevelopmentEnvironment(ctx, v.EnvironmentID)
		if err != nil {
			return err
		}
		if !e.VisibleTo(c.TeamID) {
			return aimodel.ErrNotFound
		}
		value = c.binding()
		value.ID = id
		value.TeamID = c.TeamID
		value.OwnerUserID = actor.UserID
		value.CreatedAt = now
		return nil
	}, func(store modelCommandStore, _ uuid.UUID, _ time.Time) error {
		return store.CreateModelBinding(ctx, value)
	})
}
func (s *Service) CheckModelBinding(ctx context.Context, actor Actor, key string, c CheckModelBinding) (operation.Operation, error) {
	return s.modelCommand(ctx, actor, key, c, c.TeamID, operation.TypeModelBindingCheck, outbox.EventModelCheckRequested, outbox.AggregateTypeModelCheck, func(store modelCommandStore, _ developmentEnvironmentCommandStore, _ uuid.UUID, now time.Time) error {
		b, err := store.FindModelBinding(ctx, c.TeamID, c.BindingID, actor.UserID)
		if err != nil {
			return err
		}
		p, err := store.FindModelProvider(ctx, c.TeamID, b.ProviderID, actor.UserID)
		if err != nil {
			return err
		}
		_, err = store.FindUsableModelCredential(ctx, c.TeamID, p.CredentialID, actor.UserID, now)
		return err
	}, func(store modelCommandStore, id uuid.UUID, now time.Time) error {
		return store.CreateModelCheck(ctx, aimodel.Check{ID: id, BindingID: c.BindingID, RequestedByUserID: actor.UserID, Status: "pending", Phase: "queued", CreatedAt: now, UpdatedAt: now})
	})
}
