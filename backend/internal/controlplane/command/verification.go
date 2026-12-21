package command

import (
	"context"
	"time"

	"github.com/google/uuid"

	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/persistence"
)

type VerifyDeployment struct {
	TeamID        uuid.UUID `json:"team_id"`
	DeploymentID  uuid.UUID `json:"deployment_id"`
	PolicyVersion int       `json:"policy_version"`
}

func (s *Service) VerifyDeployment(ctx context.Context, actor Actor, key string, in VerifyDeployment) (operation.Operation, error) {
	if err := requireKey(key); err != nil {
		return operation.Operation{}, err
	}
	if actor.Scope.MembershipID == nil || in.TeamID == uuid.Nil || in.DeploymentID == uuid.Nil || in.PolicyVersion < 1 {
		return operation.Operation{}, ErrInvalidCommand
	}
	if err := s.authorizeDelivery(ctx, actor, in.TeamID); err != nil {
		return operation.Operation{}, err
	}
	payload, hash, err := payloadAndHash(in)
	if err != nil {
		return operation.Operation{}, err
	}
	now := s.clock.Now().UTC()
	op := newOperation(actor, operation.TypeDeploymentVerify, key, payload, hash, nil, nil, now)
	return s.store.RunCommand(ctx, op, func(tx persistence.CommandStore) error {
		_, err := prepareDelivery(ctx, tx, actor, in.TeamID, op.ID, now)
		return err
	}, func(tx persistence.CommandStore) error {
		store := tx.(interface {
			QueueDeploymentVerification(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, uuid.UUID, uuid.UUID, int, time.Time) error
		})
		if err := store.QueueDeploymentVerification(ctx, op.ID, in.TeamID, in.DeploymentID, actor.UserID, *actor.Scope.MembershipID, in.PolicyVersion, s.clock.Now().UTC()); err != nil {
			return err
		}
		return tx.UpdateOperationStatus(ctx, op.ID, operation.StatusSucceeded, "", now)
	})
}

type VerifyArtifact struct {
	TeamID        uuid.UUID `json:"team_id"`
	OriginID      uuid.UUID `json:"origin_id"`
	PolicyVersion int       `json:"policy_version"`
}

func (s *Service) VerifyArtifact(ctx context.Context, actor Actor, key string, input VerifyArtifact) (operation.Operation, error) {
	if requireKey(key) != nil {
		return operation.Operation{}, ErrIdempotencyKeyRequired
	}
	if actor.Scope.MembershipID == nil || input.TeamID == uuid.Nil || input.OriginID == uuid.Nil || input.PolicyVersion < 1 {
		return operation.Operation{}, ErrInvalidCommand
	}
	if err := s.authorizeDelivery(ctx, actor, input.TeamID); err != nil {
		return operation.Operation{}, err
	}
	payload, hash, err := payloadAndHash(input)
	if err != nil {
		return operation.Operation{}, ErrInvalidCommand
	}
	now := s.clock.Now().UTC()
	op := newOperation(actor, operation.TypeArtifactVerify, key, payload, hash, nil, nil, now)
	return s.store.RunCommand(ctx, op, func(tx persistence.CommandStore) error {
		_, err := prepareDelivery(ctx, tx, actor, input.TeamID, op.ID, now)
		return err
	}, func(tx persistence.CommandStore) error {
		store := tx.(interface {
			QueueVerification(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, uuid.UUID, uuid.UUID, int, time.Time) error
		})
		if err := store.QueueVerification(ctx, op.ID, input.TeamID, input.OriginID, actor.UserID, *actor.Scope.MembershipID, input.PolicyVersion, now); err != nil {
			return err
		}
		return tx.UpdateOperationStatus(ctx, op.ID, operation.StatusSucceeded, "", now)
	})
}
