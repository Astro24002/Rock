package command

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/outbox"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/workspace"
)

type WorkspaceLifecycle struct {
	TeamID          uuid.UUID        `json:"team_id"`
	ProjectID       uuid.UUID        `json:"project_id"`
	WorkspaceID     uuid.UUID        `json:"workspace_id"`
	ExpectedVersion int              `json:"expected_version"`
	Action          workspace.Action `json:"action"`
}

func (c WorkspaceLifecycle) Validate() error {
	if !c.Action.Valid() || c.Action == workspace.ActionCreate {
		return ErrInvalidCommand
	}
	return (RetryWorkspace{TeamID: c.TeamID, ProjectID: c.ProjectID, WorkspaceID: c.WorkspaceID, ExpectedVersion: c.ExpectedVersion}).Validate()
}

type workspaceLifecycleStore interface {
	FindWorkspace(context.Context, uuid.UUID) (workspace.Workspace, error)
	QueueWorkspaceAction(context.Context, workspace.Workspace, int, workspace.Action, time.Time) error
}

func (s *Service) ChangeWorkspaceLifecycle(ctx context.Context, actor Actor, key string, input WorkspaceLifecycle) (operation.Operation, error) {
	if err := input.Validate(); err != nil {
		return operation.Operation{}, err
	}
	return s.queueWorkspace(ctx, actor, key, input, operation.Type("workspace."+string(input.Action)), RetryWorkspace{TeamID: input.TeamID, ProjectID: input.ProjectID, WorkspaceID: input.WorkspaceID, ExpectedVersion: input.ExpectedVersion}, input.Action, false)
}
func (s *Service) queueWorkspace(ctx context.Context, actor Actor, key string, payloadInput any, kind operation.Type, input RetryWorkspace, action workspace.Action, retry bool) (operation.Operation, error) {
	if err := requireKey(key); err != nil {
		return operation.Operation{}, err
	}
	if err := input.Validate(); err != nil {
		return operation.Operation{}, err
	}
	if err := s.authorizeEnvironmentCommand(ctx, actor, input.TeamID); err != nil {
		return operation.Operation{}, err
	}
	payload, hash, err := payloadAndHash(payloadInput)
	if err != nil {
		return operation.Operation{}, ErrInvalidCommand
	}
	now := s.clock.Now().UTC()
	op := newOperation(actor, kind, key, payload, hash, nil, nil, now)
	var current workspace.Workspace
	return s.store.RunCommand(ctx, op, func(tx persistence.CommandStore) error {
		admin, err := prepareEnvironmentCommand(ctx, tx, actor, input.TeamID, op.ID, now)
		if err != nil {
			return err
		}
		store, ok := tx.(workspaceLifecycleStore)
		if !ok {
			return errors.New("workspace lifecycle store unavailable")
		}
		current, err = store.FindWorkspace(ctx, input.WorkspaceID)
		if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && (current.TeamID != input.TeamID || current.ProjectID != input.ProjectID)) {
			return expected(CodeWorkspaceNotFound, ErrWorkspaceNotFound)
		}
		if err != nil {
			return err
		}
		if !admin && current.OwnerUserID != actor.UserID {
			return expected("WORKSPACE_OWNER_REQUIRED", ErrWorkspaceOwnerRequired)
		}
		if retry {
			if current.Status != workspace.StatusFailed {
				return expected("WORKSPACE_STATE_CONFLICT", ErrWorkspaceStateConflict)
			}
			action = current.Runtime.Action
			if !action.Valid() {
				action = workspace.ActionCreate
			}
		} else if !action.Allowed(current.Status) {
			return expected("WORKSPACE_STATE_CONFLICT", ErrWorkspaceStateConflict)
		}
		return nil
	}, func(tx persistence.CommandStore) error {
		store, ok := tx.(workspaceLifecycleStore)
		if !ok {
			return errors.New("workspace lifecycle store unavailable")
		}
		if err := store.QueueWorkspaceAction(ctx, current, input.ExpectedVersion, action, now); err != nil {
			if errors.Is(err, persistence.ErrWorkspaceVersionConflict) {
				return expected(CodeConcurrentModification, ErrConcurrentModification)
			}
			return err
		}
		event := outbox.EventWorkspaceRequested
		switch action {
		case workspace.ActionPause:
			event = outbox.EventWorkspacePauseRequested
		case workspace.ActionResume:
			event = outbox.EventWorkspaceResumeRequested
		case workspace.ActionRecycle:
			event = outbox.EventWorkspaceRecycleRequested
		}
		if err := tx.CreateOutbox(ctx, newOutbox(op.ID, event, outbox.AggregateTypeWorkspace, current.ID, now)); err != nil {
			return err
		}
		return tx.UpdateOperationStatus(ctx, op.ID, operation.StatusSucceeded, "", now)
	})
}
