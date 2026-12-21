package command

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"rock/internal/controlplane/authorization"
	"rock/internal/controlplane/devenvironment"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/outbox"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/scope"
	"rock/internal/controlplane/team"
)

var (
	ErrDevelopmentEnvironmentNotFound        = errors.New("development environment is not found")
	ErrDevelopmentEnvironmentVersionNotFound = errors.New("development environment version is not found")
	ErrDevelopmentEnvironmentOwnerRequired   = errors.New("development environment owner or admin required")
)

const (
	CodeDevelopmentEnvironmentSlugExists      = "DEVELOPMENT_ENVIRONMENT_SLUG_EXISTS"
	CodeDevelopmentEnvironmentVersionExists   = "DEVELOPMENT_ENVIRONMENT_VERSION_EXISTS"
	CodeDevelopmentEnvironmentNotFound        = "DEVELOPMENT_ENVIRONMENT_NOT_FOUND"
	CodeDevelopmentEnvironmentVersionNotFound = "DEVELOPMENT_ENVIRONMENT_VERSION_NOT_FOUND"
	CodeDevelopmentEnvironmentOwnerRequired   = "DEVELOPMENT_ENVIRONMENT_OWNER_REQUIRED"
)

type CreateDevelopmentEnvironment struct {
	TeamID      uuid.UUID            `json:"team_id"`
	Scope       devenvironment.Scope `json:"scope"`
	Slug        string               `json:"slug"`
	Name        string               `json:"name"`
	Description string               `json:"description"`
}

func (c *CreateDevelopmentEnvironment) Normalize() error {
	c.Slug = strings.ToLower(strings.TrimSpace(c.Slug))
	c.Name, c.Description = strings.TrimSpace(c.Name), strings.TrimSpace(c.Description)
	if c.Name == "" {
		c.Name = c.Slug
	}
	if !slugPattern.MatchString(c.Slug) || len(c.Name) > 200 || len(c.Description) > 500 ||
		!((c.Scope == devenvironment.ScopePlatform && c.TeamID == uuid.Nil) || (c.Scope == devenvironment.ScopeUser && c.TeamID != uuid.Nil)) {
		return ErrInvalidCommand
	}
	return nil
}

type CreateDevelopmentEnvironmentVersion struct {
	TeamID        uuid.UUID `json:"team_id"`
	EnvironmentID uuid.UUID `json:"environment_id"`
	Name          string    `json:"name"`
	devenvironment.Configuration
}

func (c *CreateDevelopmentEnvironmentVersion) Normalize() error {
	c.Name = strings.ToLower(strings.TrimSpace(c.Name))
	if c.EnvironmentID == uuid.Nil || !devenvironment.ValidVersionName(c.Name) {
		return ErrInvalidCommand
	}
	return c.Configuration.Normalize()
}

type developmentEnvironmentCommandStore interface {
	FindDevelopmentEnvironment(context.Context, uuid.UUID) (devenvironment.Environment, error)
	FindDevelopmentEnvironmentVersion(context.Context, uuid.UUID) (devenvironment.Version, error)
	CreateDevelopmentEnvironment(context.Context, devenvironment.Environment) error
	CreateDevelopmentEnvironmentVersion(context.Context, devenvironment.Version) error
	FindEffectiveMembership(context.Context, uuid.UUID, uuid.UUID, time.Time) (team.MembershipContext, error)
}

func (s *Service) authorizeEnvironmentCommand(ctx context.Context, actor Actor, teamID uuid.UUID) error {
	if teamID == uuid.Nil {
		return s.authorizer.RequirePlatformAdmin(ctx, actor)
	}
	authorizer, ok := s.authorizer.(projectAuthorizer)
	if !ok {
		return authorization.ErrTeamDeveloperRequired
	}
	return authorizer.CanCreateProject(ctx, actor, teamID)
}

func (s *Service) authorizeDelivery(ctx context.Context, actor Actor, id uuid.UUID) error {
	a, ok := s.authorizer.(interface {
		CanDeliver(context.Context, Actor, uuid.UUID) error
	})
	if !ok {
		return authorization.ErrTeamDeveloperRequired
	}
	return a.CanDeliver(ctx, actor, id)
}

func prepareEnvironmentCommand(ctx context.Context, tx persistence.CommandStore, actor Actor, teamID, operationID uuid.UUID, now time.Time) (bool, error) {
	return prepareWriter(ctx, tx, actor, teamID, operationID, now, team.Role.CanDevelop)
}
func prepareWriter(ctx context.Context, tx persistence.CommandStore, actor Actor, teamID, operationID uuid.UUID, now time.Time, allowed func(team.Role) bool) (bool, error) {
	if teamID != uuid.Nil {
		value, err := tx.FindTeam(ctx, teamID)
		if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && value.Status != team.TeamStatusActive) {
			return false, expected(CodeTeamNotFound, ErrTeamNotFound)
		}
		if err != nil {
			return false, err
		}
		if err := tx.UpdateOperationTargets(ctx, operationID, &teamID, nil, now); err != nil {
			return false, err
		}
	}
	if actor.Scope.ScopeType == scope.ScopePlatform {
		if teamID != uuid.Nil {
			return false, authorization.ErrTeamDeveloperRequired
		}
		binding, err := tx.FindEffectivePlatformAdmin(ctx, actor.UserID, now)
		if errors.Is(err, team.ErrPlatformRoleRequired) || (err == nil && (binding.UserID != actor.UserID || !binding.EffectiveAtTime(now))) {
			return false, expected("PLATFORM_ROLE_REQUIRED", authorization.ErrPlatformRoleRequired)
		}
		return true, err
	}
	store, ok := tx.(developmentEnvironmentCommandStore)
	if !ok {
		return false, errors.New("development environment command store unavailable")
	}
	value, err := store.FindEffectiveMembership(ctx, actor.UserID, teamID, now)
	if errors.Is(err, team.ErrAccessDenied) {
		return false, expected(CodeTeamDeveloperRequired, authorization.ErrTeamDeveloperRequired)
	}
	if err != nil {
		return false, err
	}
	role := value.Membership.Role
	if actor.Scope.MembershipID == nil || value.Membership.ID != *actor.Scope.MembershipID || value.Team.ID != teamID ||
		value.Team.Status != team.TeamStatusActive || value.Membership.UserID != actor.UserID || value.Membership.TeamID != teamID ||
		!value.Membership.EffectiveAtTime(now) || !allowed(role) || actor.Scope.MembershipRole == nil || *actor.Scope.MembershipRole != role {
		return false, expected(CodeTeamDeveloperRequired, authorization.ErrTeamDeveloperRequired)
	}
	return role.Has(team.RoleAdmin), nil
}

func (s *Service) CreateDevelopmentEnvironment(ctx context.Context, actor Actor, key string, input CreateDevelopmentEnvironment) (operation.Operation, error) {
	if err := requireKey(key); err != nil {
		return operation.Operation{}, err
	}
	if err := input.Normalize(); err != nil {
		return operation.Operation{}, ErrInvalidCommand
	}
	if err := s.authorizeEnvironmentCommand(ctx, actor, input.TeamID); err != nil {
		return operation.Operation{}, err
	}
	payload, hash, err := payloadAndHash(input)
	if err != nil {
		return operation.Operation{}, ErrInvalidCommand
	}
	now := s.clock.Now().UTC()
	op := newOperation(actor, operation.TypeDevelopmentEnvironmentCreate, key, payload, hash, nil, nil, now)
	return s.store.RunCommand(ctx, op, func(tx persistence.CommandStore) error {
		_, err := prepareEnvironmentCommand(ctx, tx, actor, input.TeamID, op.ID, now)
		return err
	}, func(tx persistence.CommandStore) error {
		store, ok := tx.(developmentEnvironmentCommandStore)
		if !ok {
			return errors.New("development environment command store unavailable")
		}
		value := devenvironment.Environment{ID: uuid.New(), Scope: input.Scope, Slug: input.Slug, Name: input.Name, Description: input.Description, CreatedAt: now}
		if input.Scope == devenvironment.ScopeUser {
			value.TeamID, value.OwnerUserID = &input.TeamID, &actor.UserID
		}
		if err := store.CreateDevelopmentEnvironment(ctx, value); err != nil {
			if errors.Is(err, persistence.ErrDevelopmentEnvironmentSlugExists) {
				return expected(CodeDevelopmentEnvironmentSlugExists, err)
			}
			return err
		}
		if err := tx.CreateOutbox(ctx, newOutbox(op.ID, outbox.EventDevelopmentEnvironmentCreated, outbox.AggregateTypeDevelopmentEnvironment, value.ID, now)); err != nil {
			return err
		}
		return tx.UpdateOperationStatus(ctx, op.ID, operation.StatusSucceeded, "", now)
	})
}

func (s *Service) CreateDevelopmentEnvironmentVersion(ctx context.Context, actor Actor, key string, input CreateDevelopmentEnvironmentVersion) (operation.Operation, error) {
	if err := requireKey(key); err != nil {
		return operation.Operation{}, err
	}
	if err := input.Normalize(); err != nil {
		return operation.Operation{}, ErrInvalidCommand
	}
	if err := s.authorizeEnvironmentCommand(ctx, actor, input.TeamID); err != nil {
		return operation.Operation{}, err
	}
	payload, hash, err := payloadAndHash(input)
	if err != nil {
		return operation.Operation{}, ErrInvalidCommand
	}
	now := s.clock.Now().UTC()
	op := newOperation(actor, operation.TypeDevelopmentEnvironmentVersionCreate, key, payload, hash, nil, nil, now)
	return s.store.RunCommand(ctx, op, func(tx persistence.CommandStore) error {
		admin, err := prepareEnvironmentCommand(ctx, tx, actor, input.TeamID, op.ID, now)
		if err != nil {
			return err
		}
		store, ok := tx.(developmentEnvironmentCommandStore)
		if !ok {
			return errors.New("development environment command store unavailable")
		}
		value, err := store.FindDevelopmentEnvironment(ctx, input.EnvironmentID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return expected(CodeDevelopmentEnvironmentNotFound, ErrDevelopmentEnvironmentNotFound)
		}
		if err != nil {
			return err
		}
		if (input.TeamID == uuid.Nil && value.Scope != devenvironment.ScopePlatform) ||
			(input.TeamID != uuid.Nil && (value.Scope != devenvironment.ScopeUser || value.TeamID == nil || *value.TeamID != input.TeamID)) {
			return expected(CodeDevelopmentEnvironmentNotFound, ErrDevelopmentEnvironmentNotFound)
		}
		if !admin && (value.OwnerUserID == nil || *value.OwnerUserID != actor.UserID) {
			return expected(CodeDevelopmentEnvironmentOwnerRequired, ErrDevelopmentEnvironmentOwnerRequired)
		}
		return requireRegistryCredential(ctx, tx, input.TeamID, input.Configuration, &actor.UserID, now)
	}, func(tx persistence.CommandStore) error {
		store, ok := tx.(developmentEnvironmentCommandStore)
		if !ok {
			return errors.New("development environment command store unavailable")
		}
		value := devenvironment.Version{ID: uuid.New(), EnvironmentID: input.EnvironmentID, Name: input.Name, Configuration: input.Configuration, CreatedByUserID: actor.UserID, CreatedAt: now}
		if err := store.CreateDevelopmentEnvironmentVersion(ctx, value); err != nil {
			if errors.Is(err, persistence.ErrDevelopmentEnvironmentVersionExists) {
				return expected(CodeDevelopmentEnvironmentVersionExists, err)
			}
			return err
		}
		if err := tx.CreateOutbox(ctx, newOutbox(op.ID, outbox.EventDevelopmentEnvironmentVersionCreated, outbox.AggregateTypeDevelopmentEnvironmentVersion, value.ID, now)); err != nil {
			return err
		}
		return tx.UpdateOperationStatus(ctx, op.ID, operation.StatusSucceeded, "", now)
	})
}

func resolveEnvironmentVersion(ctx context.Context, tx persistence.CommandStore, teamID, versionID uuid.UUID, now time.Time) (devenvironment.Version, error) {
	store, ok := tx.(developmentEnvironmentCommandStore)
	if !ok {
		return devenvironment.Version{}, errors.New("development environment command store unavailable")
	}
	value, err := store.FindDevelopmentEnvironmentVersion(ctx, versionID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return value, expected(CodeDevelopmentEnvironmentVersionNotFound, ErrDevelopmentEnvironmentVersionNotFound)
	}
	if err != nil {
		return value, err
	}
	environment, err := store.FindDevelopmentEnvironment(ctx, value.EnvironmentID)
	if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && !environment.VisibleTo(teamID)) {
		return value, expected(CodeDevelopmentEnvironmentVersionNotFound, ErrDevelopmentEnvironmentVersionNotFound)
	}
	if err != nil {
		return value, err
	}
	return value, requireRegistryCredential(ctx, tx, teamID, value.Configuration, nil, now)
}
