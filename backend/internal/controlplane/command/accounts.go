package command

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"rock/internal/controlplane/account"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/outbox"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/team"
)

type CreateUser struct {
	TeamID           uuid.UUID `json:"team_id"`
	Role             team.Role `json:"role"`
	Email            string    `json:"email"`
	DisplayName      string    `json:"display_name"`
	ResourceUsername string    `json:"resource_username"`
	Password         string    `json:"-"`
}

var resourceUsernamePattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,30}[a-z0-9])?$`)

type userCreationAudit struct {
	TeamID             uuid.UUID `json:"team_id"`
	Role               team.Role `json:"role"`
	Email              string    `json:"email"`
	DisplayName        string    `json:"display_name"`
	ResourceUsername   string    `json:"resource_username"`
	PasswordCommitment string    `json:"password_commitment"`
}

func (s *Service) CreateUser(ctx context.Context, actor Actor, key string, input CreateUser) (operation.Operation, error) {
	if err := requireKey(key); err != nil {
		return operation.Operation{}, err
	}
	var err error
	input.Email, err = account.NormalizeEmail(input.Email)
	input.DisplayName = strings.TrimSpace(input.DisplayName)
	input.ResourceUsername = strings.TrimSpace(input.ResourceUsername)
	if err != nil || input.Email == account.DefaultAdminEmail || input.DisplayName == "" || len(input.DisplayName) > 200 || (input.ResourceUsername != "" && !resourceUsernamePattern.MatchString(input.ResourceUsername)) || len(input.Password) < account.MinPasswordBytes || len(input.Password) > account.MaxPasswordBytes {
		return operation.Operation{}, ErrInvalidCommand
	}
	if err := s.authorizer.RequirePlatformAdmin(ctx, actor); err != nil {
		return operation.Operation{}, err
	}
	if input.TeamID == uuid.Nil || !input.Role.Valid() {
		return operation.Operation{}, ErrInvalidCommand
	}
	audit := userCreationAudit{TeamID: input.TeamID, Role: input.Role, Email: input.Email, DisplayName: input.DisplayName, ResourceUsername: input.ResourceUsername}
	contextData, _ := json.Marshal(struct {
		Actor uuid.UUID
		Email string
	}{actor.UserID, input.Email})
	audit.PasswordCommitment, err = s.credentialVault.Commitment(contextData, input.Password)
	if err != nil {
		return operation.Operation{}, err
	}
	payload, hash, err := payloadAndHash(audit)
	if err != nil {
		return operation.Operation{}, err
	}
	passwordHash, err := account.HashPassword(input.Password)
	if err != nil {
		return operation.Operation{}, ErrInvalidCommand
	}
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
		target, err := tx.FindTeam(ctx, input.TeamID)
		if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && (target.Platform || target.Status != team.TeamStatusActive)) {
			return ErrInvalidCommand
		}
		if err != nil {
			return err
		}
		store, ok := tx.(interface {
			CreateLoginUser(context.Context, identity.User, string) error
		})
		if !ok {
			return errors.New("account store unavailable")
		}
		username := input.ResourceUsername
		if username == "" {
			username = identity.ResourceUsernameForID(op.ID)
		}
		user := identity.User{ID: op.ID, Email: input.Email, DisplayName: input.DisplayName, ResourceUsername: username, Status: identity.UserStatusActive, ProfileVersion: 1, CreatedAt: now, UpdatedAt: now}
		if err := store.CreateLoginUser(ctx, user, passwordHash); err != nil {
			if errors.Is(err, account.ErrEmailExists) {
				return expected("ACCOUNT_EXISTS", err)
			}
			return err
		}
		member := team.Membership{ID: uuid.New(), TeamID: target.ID, UserID: user.ID, Role: input.Role, Status: team.MembershipStatusActive, EffectiveAt: now, Source: "account-create", Version: 1, CreatedAt: now, UpdatedAt: now}
		if err := tx.CreateMembership(ctx, member); err != nil {
			return err
		}
		if err := tx.UpdateOperationTargets(ctx, op.ID, &target.ID, &user.ID, now); err != nil {
			return err
		}
		if err := tx.CreateOutbox(ctx, newOutbox(op.ID, outbox.EventUserCreated, outbox.AggregateTypeUser, user.ID, now)); err != nil {
			return err
		}
		return tx.UpdateOperationStatus(ctx, op.ID, operation.StatusSucceeded, "", now)
	})
}
