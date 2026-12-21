package httpapi

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"rock/internal/controlplane/command"
	"rock/internal/controlplane/workspace"
)

func (h handlers) workspaceLifecycle(action workspace.Action) gin.HandlerFunc {
	return func(c *gin.Context) {
		teamID, err := commandPathID(c.Param("team_id"))
		projectID, pErr := commandPathID(c.Param("project_id"))
		workspaceID, wErr := commandPathID(c.Param("workspace_id"))
		var input struct {
			ExpectedVersion int `json:"expected_version"`
		}
		if err != nil || pErr != nil || wErr != nil || decodeCommand(c, &input) != nil {
			writeError(c, http.StatusBadRequest, "INVALID_COMMAND", "command is invalid")
			return
		}
		op, err := h.workspaceCommands.ChangeWorkspaceLifecycle(c.Request.Context(), command.Actor{UserID: sessionFrom(c).User.ID, Scope: scopeFrom(c)}, idempotencyKeyFrom(c), command.WorkspaceLifecycle{TeamID: teamID, ProjectID: projectID, WorkspaceID: workspaceID, ExpectedVersion: input.ExpectedVersion, Action: action})
		if writeCommandError(c, err) {
			return
		}
		writeSuccess(c, http.StatusOK, operationDTO{OperationID: op.ID.String()})
	}
}
