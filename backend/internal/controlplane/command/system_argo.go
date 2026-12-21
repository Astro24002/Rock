package command

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/outbox"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/projectci"
)

type ConfigureSystemArgo struct {
	ExpectedVersion int    `json:"expected_version"`
	ServerURL       string `json:"server_url"`
	Namespace       string `json:"namespace"`
	Enabled         bool   `json:"enabled"`
	Token           string `json:"-"`
}
type systemArgoAudit struct {
	ExpectedVersion int    `json:"expected_version"`
	ServerURL       string `json:"server_url"`
	Namespace       string `json:"namespace"`
	Enabled         bool   `json:"enabled"`
	TokenCommitment string `json:"token_commitment,omitempty"`
}
type systemArgoCommandStore interface {
	FindSystemArgoConfig(context.Context) (*projectci.ServerConfig, error)
	SaveSystemArgoConfig(context.Context, projectci.ServerConfig, int, uuid.UUID, *credential.Envelope) error
}

func (s *Service) ConfigureSystemArgo(ctx context.Context, actor Actor, key string, input ConfigureSystemArgo) (operation.Operation, error) {
	if err := requireKey(key); err != nil {
		return operation.Operation{}, err
	}
	if err := s.authorizer.RequirePlatformAdmin(ctx, actor); err != nil {
		return operation.Operation{}, err
	}
	c := projectci.ServerConfig{Version: input.ExpectedVersion + 1, ServerURL: input.ServerURL, Namespace: input.Namespace, Enabled: input.Enabled, HasToken: true, UpdatedAt: s.clock.Now().UTC()}
	if c.Normalize() != nil || (input.Token != "" && !credential.ValidSecret(input.Token)) || (input.ExpectedVersion == 0 && input.Token == "") {
		return operation.Operation{}, ErrInvalidCommand
	}
	audit := systemArgoAudit{ExpectedVersion: input.ExpectedVersion, ServerURL: c.ServerURL, Namespace: c.Namespace, Enabled: c.Enabled}
	if input.Token != "" {
		data, _ := json.Marshal(audit)
		var err error
		audit.TokenCommitment, err = s.credentialVault.Commitment(data, input.Token)
		if err != nil {
			return operation.Operation{}, err
		}
	}
	payload, hash, err := payloadAndHash(audit)
	if err != nil {
		return operation.Operation{}, err
	}
	now := s.clock.Now().UTC()
	op := newOperation(actor, operation.TypeSystemArgoConfigure, key, payload, hash, nil, nil, now)
	return s.store.RunCommand(ctx, op, func(tx persistence.CommandStore) error {
		if err := prepareDeploymentKey(ctx, tx, actor, op.ID, now); err != nil {
			return err
		}
		current, err := tx.(systemArgoCommandStore).FindSystemArgoConfig(ctx)
		if err != nil {
			return err
		}
		if (current == nil && input.ExpectedVersion != 0) || (current != nil && current.Version != input.ExpectedVersion) {
			return expected(CodeConcurrentModification, ErrConcurrentModification)
		}
		if input.Token == "" && (current == nil || current.ServerURL != c.ServerURL) {
			return expected("ARGO_TOKEN_REQUIRED", projectci.ErrCredential)
		}
		return nil
	}, func(tx persistence.CommandStore) error {
		var envelope *credential.Envelope
		if input.Token != "" {
			value, err := s.credentialVault.SealSystemArgo(c.ServerURL, input.Token)
			if err != nil {
				return err
			}
			envelope = &value
		}
		if err := tx.(systemArgoCommandStore).SaveSystemArgoConfig(ctx, c, input.ExpectedVersion, actor.UserID, envelope); err != nil {
			if errors.Is(err, projectci.ErrConflict) {
				return expected(CodeConcurrentModification, ErrConcurrentModification)
			}
			return err
		}
		if err := tx.CreateOutbox(ctx, newOutbox(op.ID, outbox.EventSystemArgoConfigured, outbox.AggregateTypeSystemConfig, op.ID, now)); err != nil {
			return err
		}
		return tx.UpdateOperationStatus(ctx, op.ID, operation.StatusSucceeded, "", now)
	})
}
