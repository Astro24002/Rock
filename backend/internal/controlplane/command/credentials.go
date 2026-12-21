package command

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"rock/internal/controlplane/authorization"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/outbox"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/team"
)

type RegisterCredential struct {
	TeamID    uuid.UUID       `json:"team_id"`
	Name      string          `json:"name"`
	Kind      credential.Kind `json:"kind"`
	Endpoint  string          `json:"endpoint"`
	Username  string          `json:"username"`
	Ownership string          `json:"ownership,omitempty"`
	Secret    string          `json:"-"`
}

func (c *RegisterCredential) Normalize() error {
	if c.TeamID == uuid.Nil || (c.Ownership != "" && c.Ownership != "personal" && !(c.Ownership == "team" && (c.Kind == credential.GitHTTPS || c.Kind == credential.Registry || c.Kind == credential.ModelAPIKey || c.Kind == credential.ArgoToken))) || !credential.ValidSecret(c.Secret) || credential.Normalize(&c.Name, c.Kind, &c.Endpoint, &c.Username) != nil {
		return ErrInvalidCommand
	}
	return nil
}

type credentialRegistrationAudit struct {
	TeamID           uuid.UUID       `json:"team_id"`
	Name             string          `json:"name"`
	Kind             credential.Kind `json:"kind"`
	Endpoint         string          `json:"endpoint"`
	Username         string          `json:"username"`
	Ownership        string          `json:"ownership,omitempty"`
	SecretCommitment string          `json:"secret_commitment"`
}
type RevokeCredential struct {
	TeamID       uuid.UUID `json:"team_id"`
	CredentialID uuid.UUID `json:"credential_id"`
}
type credentialCommandStore interface {
	CreateCredential(context.Context, credential.Metadata, credential.Envelope, uuid.UUID) error
	RevokeCredential(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, bool, time.Time) error
}

// Configure encryption before serving requests. Other commands do not need the vault.
func (s *Service) WithCredentialVault(vault *credential.Vault) *Service {
	s.credentialVault = vault
	return s
}

func (s *Service) RegisterCredential(ctx context.Context, actor Actor, key string, input RegisterCredential) (operation.Operation, error) {
	if input.Kind == credential.ArgoToken {
		return operation.Operation{}, ErrInvalidCommand
	}
	if err := requireKey(key); err != nil {
		return operation.Operation{}, err
	}
	if err := input.Normalize(); err != nil {
		return operation.Operation{}, err
	}
	if err := s.authorizeEnvironmentCommand(ctx, actor, input.TeamID); err != nil {
		return operation.Operation{}, err
	}
	if input.Ownership == "personal" {
		input.Ownership = ""
	}
	if input.Ownership == "team" {
		if err := s.authorizer.CanManageTeam(ctx, actor, input.TeamID); err != nil {
			return operation.Operation{}, err
		}
	}
	audit := credentialRegistrationAudit{TeamID: input.TeamID, Name: input.Name, Kind: input.Kind, Endpoint: input.Endpoint, Username: input.Username, Ownership: input.Ownership}
	contextData, _ := json.Marshal(struct {
		Actor   uuid.UUID
		Command credentialRegistrationAudit
	}{actor.UserID, audit})
	commitment, err := s.credentialVault.Commitment(contextData, input.Secret)
	if err != nil {
		return operation.Operation{}, err
	}
	audit.SecretCommitment = commitment
	payload, hash, err := payloadAndHash(audit)
	if err != nil {
		return operation.Operation{}, ErrInvalidCommand
	}
	now := s.clock.Now().UTC()
	op := newOperation(actor, operation.TypeCredentialRegister, key, payload, hash, nil, nil, now)
	return s.store.RunCommand(ctx, op, func(tx persistence.CommandStore) error {
		admin, err := prepareCredentialCommand(ctx, tx, actor, input.TeamID, op.ID, now)
		if err == nil && input.Ownership == "team" && !admin {
			return expected("TEAM_ADMIN_REQUIRED", authorization.ErrTeamAdminRequired)
		}
		return err
	}, func(tx persistence.CommandStore) error {
		store, ok := tx.(credentialCommandStore)
		if !ok {
			return errors.New("credential store unavailable")
		}
		m := credential.Metadata{ID: op.ID, TeamID: input.TeamID, OwnerUserID: actor.UserID, Ownership: input.Ownership, Name: input.Name, Kind: input.Kind, Endpoint: input.Endpoint, Username: input.Username, Status: "active", CreatedAt: now}
		sealed, err := s.credentialVault.Seal(m, input.Secret)
		if err != nil {
			return err
		}
		if err := store.CreateCredential(ctx, m, sealed, op.ID); err != nil {
			if errors.Is(err, credential.ErrNameExists) {
				return expected("CREDENTIAL_NAME_EXISTS", err)
			}
			return err
		}
		if err := tx.CreateOutbox(ctx, newOutbox(op.ID, outbox.EventCredentialRegistered, outbox.AggregateTypeCredential, m.ID, now)); err != nil {
			return err
		}
		return tx.UpdateOperationStatus(ctx, op.ID, operation.StatusSucceeded, "", now)
	})
}
func prepareCredentialCommand(ctx context.Context, tx persistence.CommandStore, actor Actor, teamID, opID uuid.UUID, now time.Time) (bool, error) {
	return prepareActiveWriter(ctx, tx, actor, teamID, opID, now, team.Role.CanDevelop)
}
func prepareDelivery(ctx context.Context, tx persistence.CommandStore, actor Actor, teamID, opID uuid.UUID, now time.Time) (bool, error) {
	return prepareActiveWriter(ctx, tx, actor, teamID, opID, now, team.Role.CanDeliver)
}
func prepareActiveWriter(ctx context.Context, tx persistence.CommandStore, actor Actor, teamID, opID uuid.UUID, now time.Time, allowed func(team.Role) bool) (bool, error) {
	user, err := tx.FindUser(ctx, actor.UserID)
	if err != nil {
		return false, err
	}
	if !user.IsActive() {
		return false, identity.ErrInactive
	}
	return prepareWriter(ctx, tx, actor, teamID, opID, now, allowed)
}
func (s *Service) RevokeCredential(ctx context.Context, actor Actor, key string, input RevokeCredential) (operation.Operation, error) {
	if err := requireKey(key); err != nil {
		return operation.Operation{}, err
	}
	if input.TeamID == uuid.Nil || input.CredentialID == uuid.Nil {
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
	op := newOperation(actor, operation.TypeCredentialRevoke, key, payload, hash, nil, nil, now)
	admin := false
	return s.store.RunCommand(ctx, op, func(tx persistence.CommandStore) error {
		var err error
		admin, err = prepareCredentialCommand(ctx, tx, actor, input.TeamID, op.ID, now)
		return err
	}, func(tx persistence.CommandStore) error {
		store, ok := tx.(credentialCommandStore)
		if !ok {
			return errors.New("credential store unavailable")
		}
		if err := store.RevokeCredential(ctx, input.TeamID, input.CredentialID, actor.UserID, admin, now); err != nil {
			if errors.Is(err, credential.ErrNotFound) {
				return expected("CREDENTIAL_NOT_FOUND", err)
			}
			return err
		}
		if err := tx.CreateOutbox(ctx, newOutbox(op.ID, outbox.EventCredentialRevoked, outbox.AggregateTypeCredential, input.CredentialID, now)); err != nil {
			return err
		}
		return tx.UpdateOperationStatus(ctx, op.ID, operation.StatusSucceeded, "", now)
	})
}
