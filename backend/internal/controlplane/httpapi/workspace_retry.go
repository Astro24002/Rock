package httpapi

import (
	"github.com/gin-gonic/gin"
	"net/http"
	"rock/internal/controlplane/command"
)

func (h handlers) retryWorkspace(c *gin.Context) {
	teamID, err := commandPathID(c.Param("team_id"))
	projectID, projectErr := commandPathID(c.Param("project_id"))
	workspaceID, workspaceErr := commandPathID(c.Param("workspace_id"))
	var input struct {
		ExpectedVersion int `json:"expected_version"`
	}
	if err != nil || projectErr != nil || workspaceErr != nil || decodeCommand(c, &input) != nil {
		writeError(c, http.StatusBadRequest, "INVALID_COMMAND", "command is invalid")
		return
	}
	op, err := h.workspaceCommands.RetryWorkspace(c.Request.Context(), command.Actor{UserID: sessionFrom(c).User.ID, Scope: scopeFrom(c)}, idempotencyKeyFrom(c), command.RetryWorkspace{TeamID: teamID, ProjectID: projectID, WorkspaceID: workspaceID, ExpectedVersion: input.ExpectedVersion})
	if writeCommandError(c, err) {
		return
	}
	writeSuccess(c, http.StatusOK, operationDTO{OperationID: op.ID.String()})
}
