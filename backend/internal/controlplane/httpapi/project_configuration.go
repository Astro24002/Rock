package httpapi

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"rock/internal/controlplane/command"
	"rock/internal/controlplane/operation"
)

type ProjectCredentialCommands interface {
	UpdateProjectRepositoryCredential(context.Context, command.Actor, string, command.UpdateProjectRepositoryCredential) (operation.Operation, error)
}

func (h handlers) updateProjectRepositoryCredential(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if h.projectCredentialCommands == nil {
		writeError(c, 503, "CREDENTIALS_UNAVAILABLE", "credential service unavailable")
		return
	}
	teamID, err := commandPathID(c.Param("team_id"))
	projectID, projectErr := commandPathID(c.Param("project_id"))
	var input struct {
		ExpectedVersion int             `json:"expected_version"`
		CredentialID    json.RawMessage `json:"credential_id"`
	}
	if err != nil || projectErr != nil || decodeCommand(c, &input) != nil || len(input.CredentialID) == 0 {
		writeError(c, 400, "INVALID_COMMAND", "invalid repository credential input")
		return
	}
	var id *uuid.UUID
	if json.Unmarshal(input.CredentialID, &id) != nil {
		writeError(c, 400, "INVALID_COMMAND", "invalid repository credential input")
		return
	}
	op, err := h.projectCredentialCommands.UpdateProjectRepositoryCredential(c.Request.Context(), command.Actor{UserID: sessionFrom(c).User.ID, Scope: scopeFrom(c)}, idempotencyKeyFrom(c), command.UpdateProjectRepositoryCredential{TeamID: teamID, ProjectID: projectID, ExpectedVersion: input.ExpectedVersion, CredentialID: id})
	if credentialCommandError(c, err) {
		return
	}
	writeSuccess(c, 200, operationDTO{OperationID: op.ID.String()})
}

func (h handlers) updateProjectDefaultEnvironment(c *gin.Context) {
	teamID, err := commandPathID(c.Param("team_id"))
	projectID, projectErr := commandPathID(c.Param("project_id"))
	var input struct {
		ExpectedVersion      int             `json:"expected_version"`
		EnvironmentVersionID json.RawMessage `json:"environment_version_id"`
	}
	if err != nil || projectErr != nil || decodeCommand(c, &input) != nil || len(input.EnvironmentVersionID) == 0 {
		writeError(c, http.StatusBadRequest, "INVALID_COMMAND", "command is invalid")
		return
	}
	var versionID *uuid.UUID
	if err := json.Unmarshal(input.EnvironmentVersionID, &versionID); err != nil {
		writeError(c, http.StatusBadRequest, "INVALID_COMMAND", "command is invalid")
		return
	}
	op, err := h.projectCommands.UpdateProjectDefaultEnvironment(c.Request.Context(), command.Actor{UserID: sessionFrom(c).User.ID, Scope: scopeFrom(c)}, idempotencyKeyFrom(c), command.UpdateProjectDefaultEnvironment{
		TeamID: teamID, ProjectID: projectID, ExpectedVersion: input.ExpectedVersion, EnvironmentVersionID: versionID,
	})
	if credentialCommandError(c, err) {
		return
	}
	writeSuccess(c, http.StatusOK, operationDTO{OperationID: op.ID.String()})
}
