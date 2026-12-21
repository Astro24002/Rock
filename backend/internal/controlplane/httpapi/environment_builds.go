package httpapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"rock/internal/controlplane/command"
	"rock/internal/controlplane/environmentbuild"
	"rock/internal/controlplane/operation"
)

type EnvironmentBuildQueries interface {
	ListEnvironmentBuilds(context.Context, uuid.UUID) ([]environmentbuild.Build, error)
}
type EnvironmentBuildCommands interface {
	BuildEnvironmentVersion(context.Context, command.Actor, string, command.BuildEnvironmentVersion) (operation.Operation, error)
}

func (h handlers) environmentBuildSettings(c *gin.Context) {
	writeSuccess(c, http.StatusOK, struct {
		RegistryPrefix string `json:"registry_prefix"`
	}{h.environmentRegistryPrefix})
}

func (h handlers) listEnvironmentBuilds(c *gin.Context) {
	id, err := commandPathID(c.Param("environment_id"))
	teamID := scopeFrom(c).ActiveTeamID
	if err != nil || teamID == nil {
		writeError(c, 400, "INVALID_COMMAND", "command is invalid")
		return
	}
	env, err := h.developmentEnvironments.FindDevelopmentEnvironment(c.Request.Context(), id)
	if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && !env.VisibleTo(*teamID)) {
		writeError(c, 404, command.CodeDevelopmentEnvironmentNotFound, "environment is not found")
		return
	}
	if err != nil {
		writeError(c, 500, "INTERNAL_ERROR", "internal server error")
		return
	}
	values, err := h.environmentBuilds.ListEnvironmentBuilds(c.Request.Context(), id)
	if err != nil {
		writeError(c, 500, "INTERNAL_ERROR", "internal server error")
		return
	}
	writeSuccess(c, http.StatusOK, values)
}
func (h handlers) buildEnvironmentVersion(c *gin.Context) {
	var body struct {
		PublishCredentialID *uuid.UUID `json:"publish_credential_id"`
		SourceVersionID     uuid.UUID  `json:"source_version_id"`
		Name                string     `json:"name"`
		Script              string     `json:"script"`
	}
	if decodeCommand(c, &body) != nil {
		writeError(c, 400, "INVALID_COMMAND", "command is invalid")
		return
	}
	teamID, _, err := environmentCommandScope(c)
	if err != nil {
		writeError(c, 400, "INVALID_COMMAND", "command is invalid")
		return
	}
	id, err := commandPathID(c.Param("environment_id"))
	if err != nil {
		writeError(c, 400, "INVALID_COMMAND", "command is invalid")
		return
	}
	op, err := h.environmentBuildCommands.BuildEnvironmentVersion(c.Request.Context(), command.Actor{UserID: sessionFrom(c).User.ID, Scope: scopeFrom(c)}, idempotencyKeyFrom(c), command.BuildEnvironmentVersion{TeamID: teamID, EnvironmentID: id, SourceVersionID: body.SourceVersionID, Name: body.Name, Script: body.Script, PublishCredentialID: body.PublishCredentialID})
	if errors.Is(err, environmentbuild.ErrInProgress) {
		writeError(c, 409, "ENVIRONMENT_BUILD_IN_PROGRESS", "environment build already in progress")
		return
	}
	if credentialCommandError(c, err) {
		return
	}
	writeSuccess(c, http.StatusOK, operationDTO{OperationID: op.ID.String()})
}
