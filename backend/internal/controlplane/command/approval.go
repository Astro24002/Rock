package command

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"rock/internal/controlplane/authorization"
	"rock/internal/controlplane/delivery"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/team"
)

func (s *Service) PromotionApproval(ctx context.Context, actor Actor, key string, in delivery.ApprovalAction) (operation.Operation, error) {
	if err := requireKey(key); err != nil {
		return operation.Operation{}, err
	}
	in.Reason = strings.TrimSpace(in.Reason)
	in.Recovery = strings.TrimSpace(in.Recovery)
	if actor.Scope.MembershipID == nil || in.TeamID == uuid.Nil || in.SubjectID == uuid.Nil || utf8.RuneCountInString(in.Reason) > 256 || utf8.RuneCountInString(in.Recovery) > 512 {
		return operation.Operation{}, ErrInvalidCommand
	}
	switch in.Action {
	case "policy":
		if in.Version < 0 || (in.Publisher == uuid.Nil) != (in.Reviewer == uuid.Nil) || in.Publisher != uuid.Nil && in.Publisher == in.Reviewer {
			return operation.Operation{}, ErrInvalidCommand
		}
	case "request":
		if in.Reason == "" || in.Recovery == "" || len(in.Hash) != 71 || !in.Target.Resources.Valid() || in.Target.TargetID == uuid.Nil || in.Target.TargetVersion < 1 {
			return operation.Operation{}, ErrInvalidCommand
		}
	case "approve", "reject":
		if in.Reason == "" || len(in.Hash) != 71 {
			return operation.Operation{}, ErrInvalidCommand
		}
	default:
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
	op := newOperation(actor, operation.TypePromotionApproval, key, payload, hash, nil, nil, now)
	result, err := s.store.RunCommand(ctx, op, func(tx persistence.CommandStore) error {
		admin, err := prepareDelivery(ctx, tx, actor, in.TeamID, op.ID, now)
		if err != nil {
			return err
		}
		if in.Action == "policy" && !admin || in.Action != "policy" && !actor.Scope.MembershipRole.Has(team.RoleRelease) {
			return expected("APPROVAL_DENIED", delivery.ErrProtected)
		}
		return nil
	}, func(tx persistence.CommandStore) error {
		store := tx.(interface {
			ApplyApproval(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, delivery.ApprovalAction, func() time.Time) error
		})
		err := store.ApplyApproval(ctx, op.ID, actor.UserID, *actor.Scope.MembershipID, in, s.clock.Now)
		switch {
		case errors.Is(err, delivery.ErrProtected):
			return expected("APPROVAL_DENIED", err)
		case errors.Is(err, delivery.ErrConflict):
			return expected("APPROVAL_STALE", err)
		case err != nil:
			return err
		}
		return tx.UpdateOperationStatus(ctx, op.ID, operation.StatusSucceeded, "", s.clock.Now().UTC())
	})
	// Replays return the persisted operation without running either callback.
	if err == nil && result.Status == operation.StatusFailed {
		switch result.ErrorCode {
		case "APPROVAL_DENIED":
			err = delivery.ErrProtected
		case "APPROVAL_STALE":
			err = delivery.ErrConflict
		case CodeTeamDeveloperRequired:
			err = authorization.ErrTeamDeveloperRequired
		case CodeTeamNotFound:
			err = ErrTeamNotFound
		}
	}
	return result, err
}
