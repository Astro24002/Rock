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
	ErrIdempotencyConflict     = errors.New("operation idempotency conflict")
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
	FindOperationByIdempotency(context.Context, uuid.UUID, string) (operation.Operation, error)
	FindActiveOrAnyMembership(context.Context, uuid.UUID) (team.Membership, error)
	FindUser(context.Context, uuid.UUID) (identity.User, error)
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
	if existing, replay, err := s.replay(ctx, actor, idempotencyKey, hash); replay || err != nil {
		return existing, err
	}

	now := s.clock.Now().UTC()
	op := newOperation(actor, operation.TypeTeamCreate, idempotencyKey, payload, hash, nil, nil, now)
	return s.store.RunCommand(ctx, op, func(tx persistence.CommandStore) error {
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
	if existing, replay, err := s.replay(ctx, actor, idempotencyKey, hash); replay || err != nil {
		return existing, err
	}

	now := s.clock.Now().UTC()
	effectiveAt := command.EffectiveAt
	if effectiveAt.IsZero() {
		effectiveAt = now
	}
	var targetUserID *uuid.UUID
	if _, err := s.store.FindUser(ctx, command.UserID); err == nil {
		targetUserID = &command.UserID
	} else if !errors.Is(err, identity.ErrUserNotFound) {
		return operation.Operation{}, err
	}
	op := newOperation(actor, operation.TypeMembershipGrant, idempotencyKey, payload, hash, &command.TeamID, targetUserID, now)
	return s.store.RunCommand(ctx, op, func(tx persistence.CommandStore) error {
		if err := requireActiveTeam(ctx, tx, command.TeamID); err != nil {
			return err
		}
		user, err := tx.FindUser(ctx, command.UserID)
		if errors.Is(err, identity.ErrUserNotFound) {
			return expected(CodeUserNotFound, identity.ErrUserNotFound)
		}
		if err != nil {
			return err
		}
		if !user.IsActive() {
			return expected(CodeUserInactive, ErrUserInactive)
		}
		if _, err := tx.FindActiveMembership(ctx, command.UserID, command.TeamID); err == nil {
			return expected(CodeMembershipAlreadyActive, ErrMembershipAlreadyActive)
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		membership := team.Membership{ID: uuid.New(), TeamID: command.TeamID, UserID: command.UserID, Role: command.Role, Status: team.MembershipStatusActive, EffectiveAt: effectiveAt, ExpiresAt: command.ExpiresAt, Source: "control-plane-command", Version: 1, CreatedAt: now, UpdatedAt: now}
		if err := tx.CreateMembership(ctx, membership); err != nil {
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
	if existing, replay, err := s.replay(ctx, actor, idempotencyKey, hash); replay || err != nil {
		return existing, err
	}

	now := s.clock.Now().UTC()
	var targetUserID *uuid.UUID
	if membership, err := s.store.FindActiveOrAnyMembership(ctx, command.MembershipID); err == nil {
		targetUserID = &membership.UserID
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return operation.Operation{}, err
	}
	op := newOperation(actor, operation.TypeMembershipRevoke, idempotencyKey, payload, hash, &command.TeamID, targetUserID, now)
	return s.store.RunCommand(ctx, op, func(tx persistence.CommandStore) error {
		if err := requireActiveTeam(ctx, tx, command.TeamID); err != nil {
			return err
		}
		membership, err := tx.FindActiveOrAnyMembership(ctx, command.MembershipID)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return expected(CodeMembershipNotActive, ErrMembershipNotActive)
		}
		if err != nil {
			return err
		}
		if membership.TeamID != command.TeamID || membership.Status != team.MembershipStatusActive {
			return expected(CodeMembershipNotActive, ErrMembershipNotActive)
		}
		revoked, err := tx.RevokeMembership(ctx, command.MembershipID, command.ExpectedVersion, now)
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

func (s *Service) replay(ctx context.Context, actor Actor, key string, hash [32]byte) (operation.Operation, bool, error) {
	existing, err := s.store.FindOperationByIdempotency(ctx, actor.UserID, key)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return operation.Operation{}, false, nil
	}
	if err != nil {
		return operation.Operation{}, false, err
	}
	if existing.CommandHash != hash {
		return operation.Operation{}, true, ErrIdempotencyConflict
	}
	return existing, true, nil
}

func requireKey(key string) error {
	if strings.TrimSpace(key) == "" {
		return ErrIdempotencyKeyRequired
	}
	return nil
}
func payloadAndHash(command any) ([]byte, [32]byte, error) {
	payload, err := CanonicalPayload(command)
	if err != nil {
		return nil, [32]byte{}, err
	}
	hash, err := CanonicalHash(command)
	return payload, hash, err
}
func expected(code string, err error) error { return persistence.ExpectedFailure(code, err) }
func requireActiveTeam(ctx context.Context, tx persistence.CommandStore, id uuid.UUID) error {
	value, err := tx.FindTeam(ctx, id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return expected(CodeTeamNotFound, ErrTeamNotFound)
	}
	if err != nil {
		return err
	}
	if value.Status != team.TeamStatusActive {
		return expected(CodeTeamNotFound, ErrTeamNotFound)
	}
	return nil
}
func newOperation(actor Actor, kind operation.Type, key string, payload []byte, hash [32]byte, teamID, targetUserID *uuid.UUID, now time.Time) operation.Operation {
	return operation.Operation{ID: uuid.New(), Type: kind, Status: operation.StatusPending, ActorUserID: actor.UserID, ScopeType: actor.Scope.ScopeType, TeamID: teamID, TargetUserID: targetUserID, RequestID: actor.Scope.RequestID, IdempotencyKey: key, CommandHash: hash, CommandPayload: payload, CreatedAt: now, UpdatedAt: now}
}
func newOutbox(operationID uuid.UUID, eventType outbox.EventType, aggregateType outbox.AggregateType, aggregateID uuid.UUID, now time.Time) outbox.Message {
	payload := []byte(`{"aggregate_id":"` + aggregateID.String() + `"}`)
	return outbox.Message{ID: uuid.New(), OperationID: operationID, EventType: eventType, AggregateType: aggregateType, AggregateID: aggregateID, Payload: payload, Status: outbox.StatusPending, AvailableAt: now, CreatedAt: now, UpdatedAt: now}
}
