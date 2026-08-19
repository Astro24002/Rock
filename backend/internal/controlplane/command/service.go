package command

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"rock/internal/controlplane/authorization"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/outbox"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/team"
)

var (
	ErrIdempotencyKeyRequired  = errors.New("idempotency key is required")
	ErrIdempotencyConflict     = persistence.ErrOperationIdempotencyConflict
	ErrInvalidCommand          = errors.New("invalid command")
	ErrTeamSlugAlreadyExists   = errors.New("team slug already exists")
	ErrUserInactive            = errors.New("user is inactive")
	ErrTeamNotFound            = errors.New("team not found")
	ErrMembershipAlreadyActive = errors.New("membership already active")
	ErrMembershipNotActive     = errors.New("membership not active")
	ErrConcurrentModification  = errors.New("concurrent modification")
)

const (
	CodeTeamSlugAlreadyExists   = "TEAM_SLUG_ALREADY_EXISTS"
	CodeUserNotFound            = "USER_NOT_FOUND"
	CodeUserInactive            = "USER_INACTIVE"
	CodeTeamNotFound            = "TEAM_NOT_FOUND"
	CodeMembershipAlreadyActive = "MEMBERSHIP_ALREADY_ACTIVE"
	CodeMembershipNotActive     = "MEMBERSHIP_NOT_ACTIVE"
	CodeConcurrentModification  = "CONCURRENT_MODIFICATION"
)

type Actor = authorization.Actor

type Authorizer interface {
	RequirePlatformAdmin(context.Context, authorization.Actor) error
	CanManageTeam(context.Context, authorization.Actor, uuid.UUID) error
}

type Clock interface{ Now() time.Time }

type Store interface {
	persistence.CommandTransactionRunner
}

type Service struct {
	store      Store
	authorizer Authorizer
	clock      Clock
}

func NewService(store Store, authorizer Authorizer, clock Clock) *Service {
	return &Service{store: store, authorizer: authorizer, clock: clock}
}

func (s *Service) CreateTeam(ctx context.Context, actor Actor, idempotencyKey string, command CreateTeam) (operation.Operation, error) {
	if err := requireKey(idempotencyKey); err != nil {
		return operation.Operation{}, err
	}
	if err := command.Normalize(); err != nil {
		return operation.Operation{}, ErrInvalidCommand
	}
	if err := s.authorizer.RequirePlatformAdmin(ctx, actor); err != nil {
		return operation.Operation{}, err
	}
	payload, hash, err := payloadAndHash(command)
	if err != nil {
		return operation.Operation{}, ErrInvalidCommand
	}
	now := s.clock.Now().UTC()
	op := newOperation(actor, operation.TypeTeamCreate, idempotencyKey, payload, hash, nil, nil, now)
	return s.store.RunCommand(ctx, op, noPreparation, func(tx persistence.CommandStore) error {
		created := team.Team{ID: uuid.New(), Slug: command.Slug, Name: command.Name, Status: team.TeamStatusActive, ConfigVersion: 1, CreatedAt: now, UpdatedAt: now}
		if err := tx.CreateTeam(ctx, created); err != nil {
			if errors.Is(err, persistence.ErrTeamSlugAlreadyExists) {
				return expected(CodeTeamSlugAlreadyExists, ErrTeamSlugAlreadyExists)
			}
			return err
		}
		if err := tx.CreateOutbox(ctx, newOutbox(op.ID, outbox.EventTeamCreated, outbox.AggregateTypeTeam, created.ID, now)); err != nil {
			return err
		}
		return tx.UpdateOperationStatus(ctx, op.ID, operation.StatusSucceeded, "", now)
	})
}

func (s *Service) GrantMembership(ctx context.Context, actor Actor, idempotencyKey string, command GrantMembership) (operation.Operation, error) {
	if err := requireKey(idempotencyKey); err != nil {
		return operation.Operation{}, err
	}
	if err := command.Normalize(); err != nil {
		return operation.Operation{}, ErrInvalidCommand
	}
	if err := s.authorizer.CanManageTeam(ctx, actor, command.TeamID); err != nil {
		return operation.Operation{}, err
	}
	payload, hash, err := payloadAndHash(command)
	if err != nil {
		return operation.Operation{}, ErrInvalidCommand
	}
	now := s.clock.Now().UTC()
	effectiveAt := command.EffectiveAt
	if effectiveAt.IsZero() {
		effectiveAt = now
	}
	op := newOperation(actor, operation.TypeMembershipGrant, idempotencyKey, payload, hash, nil, nil, now)
	return s.store.RunCommand(ctx, op, func(tx persistence.CommandStore) error {
		value, teamErr := tx.FindTeam(ctx, command.TeamID)
		var resolvedTeamID *uuid.UUID
		teamInvalid := errors.Is(teamErr, gorm.ErrRecordNotFound)
		if teamErr != nil && !teamInvalid {
			return teamErr
		}
		if !teamInvalid && value.Status == team.TeamStatusActive {
			resolvedTeamID = &value.ID
		} else {
			teamInvalid = true
		}

		user, err := tx.FindUser(ctx, command.UserID)
		userMissing := errors.Is(err, identity.ErrUserNotFound)
		if err != nil && !userMissing {
			return err
		}
		var resolvedUserID *uuid.UUID
		if !userMissing {
			resolvedUserID = &user.ID
		}
		if err := tx.UpdateOperationTargets(ctx, op.ID, resolvedTeamID, resolvedUserID, now); err != nil {
			return err
		}
		if teamInvalid {
			return expected(CodeTeamNotFound, ErrTeamNotFound)
		}
		if userMissing {
			return expected(CodeUserNotFound, identity.ErrUserNotFound)
		}
		if !user.IsActive() {
			return expected(CodeUserInactive, ErrUserInactive)
		}
		return nil
	}, func(tx persistence.CommandStore) error {
		if command.ExpiresAt != nil && !command.ExpiresAt.After(effectiveAt) {
			return ErrInvalidCommand
		}
		if _, err := tx.FindActiveMembership(ctx, command.UserID, command.TeamID); err == nil {
			return expected(CodeMembershipAlreadyActive, ErrMembershipAlreadyActive)
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		membership := team.Membership{ID: uuid.New(), TeamID: command.TeamID, UserID: command.UserID, Role: command.Role, Status: team.MembershipStatusActive, EffectiveAt: effectiveAt, ExpiresAt: command.ExpiresAt, Source: "control-plane-command", Version: 1, CreatedAt: now, UpdatedAt: now}
		if err := tx.CreateMembership(ctx, membership); err != nil {
			if errors.Is(err, persistence.ErrMembershipAlreadyActive) {
				return expected(CodeMembershipAlreadyActive, ErrMembershipAlreadyActive)
			}
			return err
		}
		if err := tx.CreateOutbox(ctx, newOutbox(op.ID, outbox.EventMembershipGranted, outbox.AggregateTypeMembership, membership.ID, now)); err != nil {
			return err
		}
		return tx.UpdateOperationStatus(ctx, op.ID, operation.StatusSucceeded, "", now)
	})
}

func (s *Service) RevokeMembership(ctx context.Context, actor Actor, idempotencyKey string, command RevokeMembership) (operation.Operation, error) {
	if err := requireKey(idempotencyKey); err != nil {
		return operation.Operation{}, err
	}
	if err := command.Validate(); err != nil {
		return operation.Operation{}, ErrInvalidCommand
	}
	if err := s.authorizer.CanManageTeam(ctx, actor, command.TeamID); err != nil {
		return operation.Operation{}, err
	}
	payload, hash, err := payloadAndHash(command)
	if err != nil {
		return operation.Operation{}, ErrInvalidCommand
	}
	now := s.clock.Now().UTC()
	op := newOperation(actor, operation.TypeMembershipRevoke, idempotencyKey, payload, hash, nil, nil, now)
	return s.store.RunCommand(ctx, op, func(tx persistence.CommandStore) error {
		value, err := tx.FindTeam(ctx, command.TeamID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return expected(CodeTeamNotFound, ErrTeamNotFound)
		}
		if err != nil {
			return err
		}
		if err := tx.UpdateOperationTargets(ctx, op.ID, &value.ID, nil, now); err != nil {
			return err
		}
		if value.Status != team.TeamStatusActive {
			return expected(CodeTeamNotFound, ErrTeamNotFound)
		}
		membership, err := tx.FindActiveOrAnyMembership(ctx, command.MembershipID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return expected(CodeMembershipNotActive, ErrMembershipNotActive)
		}
		if err != nil {
			return err
		}
		if err := tx.UpdateOperationTargets(ctx, op.ID, &value.ID, &membership.UserID, now); err != nil {
			return err
		}
		if membership.TeamID != command.TeamID || membership.Status != team.MembershipStatusActive {
			return expected(CodeMembershipNotActive, ErrMembershipNotActive)
		}
		return nil
	}, func(tx persistence.CommandStore) error {
		membership, err := tx.FindActiveOrAnyMembership(ctx, command.MembershipID)
		if err != nil {
			return err
		}
		revoked, err := tx.RevokeMembership(ctx, membership.ID, command.ExpectedVersion, now)
		if errors.Is(err, persistence.ErrMembershipVersionConflict) {
			return expected(CodeConcurrentModification, ErrConcurrentModification)
		}
		if err != nil {
			return err
		}
		if err := tx.CreateOutbox(ctx, newOutbox(op.ID, outbox.EventMembershipRevoked, outbox.AggregateTypeMembership, revoked.ID, now)); err != nil {
			return err
		}
		return tx.UpdateOperationStatus(ctx, op.ID, operation.StatusSucceeded, "", now)
	})
}

func requireKey(key string) error {
	if strings.TrimSpace(key) == "" {
		return ErrIdempotencyKeyRequired
	}
	return nil
}
func noPreparation(persistence.CommandStore) error { return nil }
func payloadAndHash(command any) ([]byte, [32]byte, error) {
	payload, err := CanonicalPayload(command)
	if err != nil {
		return nil, [32]byte{}, err
	}
	hash, err := CanonicalHash(command)
	return payload, hash, err
}
func expected(code string, err error) error { return persistence.ExpectedFailure(code, err) }
func newOperation(actor Actor, kind operation.Type, key string, payload []byte, hash [32]byte, teamID, targetUserID *uuid.UUID, now time.Time) operation.Operation {
	return operation.Operation{ID: uuid.New(), Type: kind, Status: operation.StatusPending, ActorUserID: actor.UserID, ScopeType: actor.Scope.ScopeType, TeamID: teamID, TargetUserID: targetUserID, RequestID: actor.Scope.RequestID, IdempotencyKey: key, CommandHash: hash, CommandPayload: payload, CreatedAt: now, UpdatedAt: now}
}
func newOutbox(operationID uuid.UUID, eventType outbox.EventType, aggregateType outbox.AggregateType, aggregateID uuid.UUID, now time.Time) outbox.Message {
	payload := []byte(`{"aggregate_id":"` + aggregateID.String() + `"}`)
	return outbox.Message{ID: uuid.New(), OperationID: operationID, EventType: eventType, AggregateType: aggregateType, AggregateID: aggregateID, Payload: payload, Status: outbox.StatusPending, AvailableAt: now, CreatedAt: now, UpdatedAt: now}
}
