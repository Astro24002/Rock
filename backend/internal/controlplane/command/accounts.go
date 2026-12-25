package command

import (
	"context"
	"crypto/sha256"
	"errors"
	"strings"

	"github.com/google/uuid"
	"rock/internal/controlplane/account"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/outbox"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/team"
)

type CreateUser struct {
	TeamID      uuid.UUID `json:"team_id"`
	Role        team.Role `json:"role"`
	Email       string    `json:"email"`
	DisplayName string    `json:"display_name"`
}

func (s *Service) CreateUser(ctx context.Context, actor Actor, key string, input CreateUser) (operation.Operation, error) {
	if err := requireKey(key); err != nil {
		return operation.Operation{}, err
	}
	input.DisplayName = strings.TrimSpace(input.DisplayName)
	if input.DisplayName == "" {
		input.DisplayName, _, _ = strings.Cut(strings.TrimSpace(input.Email), "@")
	}
	var err error
	input.Email, err = account.NormalizeEmail(input.Email)
	if err != nil || input.Email == account.DefaultAdminEmail || input.DisplayName == "" || len(input.DisplayName) > 200 {
		return operation.Operation{}, ErrInvalidCommand
	}
	if err := s.authorizer.RequirePlatformAdmin(ctx, actor); err != nil {
		return operation.Operation{}, err
	}
	if input.TeamID == uuid.Nil && input.Role != "" || input.TeamID != uuid.Nil && !input.Role.Valid() {
		return operation.Operation{}, ErrInvalidCommand
	}
	payload, err := CanonicalPayload(input)
	if err != nil {
		return operation.Operation{}, err
	}
	hash := sha256.Sum256(payload)
	now := s.clock.Now().UTC()
	op := newOperation(actor, operation.TypeUserCreate, key, payload, hash, nil, nil, now)
	return s.store.RunCommand(ctx, op, func(tx persistence.CommandStore) error {
		user, err := tx.FindUser(ctx, actor.UserID)
		if err != nil {
			return err
		}
		if !user.IsActive() {
			return identity.ErrInactive
		}
		_, err = prepareEnvironmentCommand(ctx, tx, actor, uuid.Nil, op.ID, now)
		return err
	}, func(tx persistence.CommandStore) error {
		store, ok := tx.(*persistence.Repository)
		if !ok {
			return errors.New("account store unavailable")
		}
		if err := store.CheckAccountCreation(ctx, actor.UserID, input.TeamID, now); err != nil {
			return err
		}
		user := identity.User{ID: op.ID, Email: input.Email, DisplayName: input.DisplayName, ResourceUsername: identity.ResourceUsernameForID(op.ID), Status: identity.UserStatusActive, ProfileVersion: 1, CreatedAt: now, UpdatedAt: now}
		if err := store.CreateLoginUser(ctx, user, account.DefaultInitialHash); err != nil {
			if errors.Is(err, account.ErrEmailExists) {
				return expected("ACCOUNT_EXISTS", err)
			}
			return err
		}
		var teamID *uuid.UUID
		if input.TeamID != uuid.Nil {
			teamID = &input.TeamID
			member := team.Membership{ID: uuid.New(), TeamID: input.TeamID, UserID: user.ID, Role: input.Role, Status: team.MembershipStatusActive, EffectiveAt: now, Source: "account-create", Version: 1, CreatedAt: now, UpdatedAt: now}
			if err := tx.CreateMembership(ctx, member); err != nil {
				return err
			}
		}
		if err := store.AccountCreated(ctx, actor.UserID, user.ID, now); err != nil {
			return err
		}
		if err := tx.UpdateOperationTargets(ctx, op.ID, teamID, &user.ID, now); err != nil {
			return err
		}
		if err := tx.CreateOutbox(ctx, newOutbox(op.ID, outbox.EventUserCreated, outbox.AggregateTypeUser, user.ID, now)); err != nil {
			return err
		}
		return tx.UpdateOperationStatus(ctx, op.ID, operation.StatusSucceeded, "", now)
	})
}
