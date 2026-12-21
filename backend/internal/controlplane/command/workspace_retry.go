package command

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"rock/internal/controlplane/operation"
)

var ErrWorkspaceOwnerRequired = errors.New("workspace owner or administrator required")
var ErrWorkspaceStateConflict = errors.New("workspace state does not allow this action")

type RetryWorkspace struct {
	TeamID          uuid.UUID `json:"team_id"`
	ProjectID       uuid.UUID `json:"project_id"`
	WorkspaceID     uuid.UUID `json:"workspace_id"`
	ExpectedVersion int       `json:"expected_version"`
}

func (c RetryWorkspace) Validate() error {
	if c.TeamID == uuid.Nil || c.ProjectID == uuid.Nil || c.WorkspaceID == uuid.Nil || c.ExpectedVersion <= 0 {
		return ErrInvalidCommand
	}
	return nil
}

func (s *Service) RetryWorkspace(ctx context.Context, actor Actor, key string, input RetryWorkspace) (operation.Operation, error) {
	return s.queueWorkspace(ctx, actor, key, input, operation.TypeWorkspaceProvisionRetry, input, "", true)
}
