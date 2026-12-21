package command

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"rock/internal/controlplane/delivery"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/outbox"
	"rock/internal/controlplane/persistence"
)

type RequestDeployment struct {
	TeamID    uuid.UUID `json:"team_id"`
	BindingID uuid.UUID `json:"binding_id"`
	delivery.Request
}

func (s *Service) RequestDeployment(ctx context.Context, actor Actor, key string, in RequestDeployment, observed delivery.Plan) (operation.Operation, error) {
	if err := requireKey(key); err != nil {
		return operation.Operation{}, err
	}
	in.Reason = strings.TrimSpace(in.Reason)
	in.ExitPlan = strings.TrimSpace(in.ExitPlan)
	if utf8.RuneCountInString(in.ExitPlan) > 512 || in.ExpectedGeneration == 0 && in.ExitPlan == "" {
		return operation.Operation{}, delivery.ErrInvalid
	}
	in.ExpiresAt = in.ExpiresAt.UTC()
	if in.TeamID == uuid.Nil || in.BindingID == uuid.Nil || actor.Scope.MembershipID == nil || in.ReleaseID == uuid.Nil || in.ConfigVersion < 1 || in.ExpectedGeneration < 0 || len(in.PlanHash) != 71 || in.Reason == "" || utf8.RuneCountInString(in.Reason) > 256 {
		return operation.Operation{}, delivery.ErrInvalid
	}
	if err := s.authorizeDelivery(ctx, actor, in.TeamID); err != nil {
		return operation.Operation{}, err
	}
	payload, hash, err := payloadAndHash(in)
	if err != nil {
		return operation.Operation{}, err
	}
	now := s.clock.Now().UTC()
	op := newOperation(actor, operation.TypeDeploymentRequest, key, payload, hash, nil, nil, now)
	return s.store.RunCommand(ctx, op, func(tx persistence.CommandStore) error {
		_, err := prepareDelivery(ctx, tx, actor, in.TeamID, op.ID, now)
		return err
	}, func(tx persistence.CommandStore) error {
		store := tx.(interface {
			QueueDeployment(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, uuid.UUID, uuid.UUID, delivery.Request, delivery.Plan, func() time.Time) error
		})
		if err := store.QueueDeployment(ctx, op.ID, in.TeamID, in.BindingID, actor.UserID, *actor.Scope.MembershipID, in.Request, observed, s.clock.Now); err != nil {
			return err
		}
		if err := tx.CreateOutbox(ctx, newOutbox(op.ID, outbox.EventDeploymentRequested, outbox.AggregateTypeDeployment, op.ID, now)); err != nil {
			return err
		}
		return tx.UpdateOperationStatus(ctx, op.ID, operation.StatusSucceeded, "", now)
	})
}
