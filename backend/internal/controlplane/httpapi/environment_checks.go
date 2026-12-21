package httpapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"rock/internal/controlplane/command"
	"rock/internal/controlplane/environmentcheck"
	"rock/internal/controlplane/operation"
)

type EnvironmentCheckQueries interface {
	ListEnvironmentChecks(context.Context, uuid.UUID) ([]environmentcheck.Check, error)
}
type EnvironmentCheckCommands interface {
	CheckEnvironmentVersion(context.Context, command.Actor, string, command.CheckEnvironmentVersion) (operation.Operation, error)
}

func (h handlers) listEnvironmentChecks(c *gin.Context) {
	id, err := commandPathID(c.Param("version_id"))
	teamID := scopeFrom(c).ActiveTeamID
	if err != nil || teamID == nil {
		writeError(c, 400, "INVALID_COMMAND", "command is invalid")
		return
	}
	version, err := h.developmentEnvironments.FindDevelopmentEnvironmentVersion(c.Request.Context(), id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		writeError(c, 404, command.CodeDevelopmentEnvironmentVersionNotFound, "environment version is not found")
		return
	}
	if err != nil {
		writeError(c, 500, "INTERNAL_ERROR", "internal server error")
		return
	}
	env, err := h.developmentEnvironments.FindDevelopmentEnvironment(c.Request.Context(), version.EnvironmentID)
	if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && !env.VisibleTo(*teamID)) {
		writeError(c, 404, command.CodeDevelopmentEnvironmentVersionNotFound, "environment version is not found")
		return
	}
	if err != nil {
		writeError(c, 500, "INTERNAL_ERROR", "internal server error")
		return
	}
	values, err := h.environmentChecks.ListEnvironmentChecks(c.Request.Context(), id)
	if err != nil {
		writeError(c, 500, "INTERNAL_ERROR", "internal server error")
		return
	}
	writeSuccess(c, http.StatusOK, values)
}
func (h handlers) checkEnvironmentVersion(c *gin.Context) {
	var input struct{}
	if decodeCommand(c, &input) != nil {
		writeError(c, 400, "INVALID_COMMAND", "command is invalid")
		return
	}
	teamID, _, err := environmentCommandScope(c)
	if err != nil {
		writeError(c, 400, "INVALID_COMMAND", "command is invalid")
		return
	}
	id, err := commandPathID(c.Param("version_id"))
	if err != nil {
		writeError(c, 400, "INVALID_COMMAND", "command is invalid")
		return
	}
	op, err := h.environmentCheckCommands.CheckEnvironmentVersion(c.Request.Context(), command.Actor{UserID: sessionFrom(c).User.ID, Scope: scopeFrom(c)}, idempotencyKeyFrom(c), command.CheckEnvironmentVersion{TeamID: teamID, VersionID: id})
	if errors.Is(err, environmentcheck.ErrInProgress) {
		writeError(c, 409, "ENVIRONMENT_CHECK_IN_PROGRESS", "environment version check already in progress")
		return
	}
	if credentialCommandError(c, err) {
		return
	}
	writeSuccess(c, http.StatusOK, operationDTO{OperationID: op.ID.String()})
}
