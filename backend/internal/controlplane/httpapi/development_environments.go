package httpapi

import (
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"rock/internal/controlplane/command"
	"rock/internal/controlplane/devenvironment"
)

type developmentEnvironmentDTO struct {
	ID          uuid.UUID            `json:"id"`
	TeamID      *uuid.UUID           `json:"team_id"`
	OwnerUserID *uuid.UUID           `json:"owner_user_id"`
	Scope       devenvironment.Scope `json:"scope"`
	Slug        string               `json:"slug"`
	Name        string               `json:"name"`
	Description string               `json:"description"`
	CreatedAt   time.Time            `json:"created_at"`
}

type developmentEnvironmentVersionDTO struct {
	ID            uuid.UUID `json:"id"`
	EnvironmentID uuid.UUID `json:"environment_id"`
	Name          string    `json:"name"`
	devenvironment.Configuration
	Status          string    `json:"status"`
	CreatedByUserID uuid.UUID `json:"created_by_user_id"`
	CreatedAt       time.Time `json:"created_at"`
}

func (h handlers) listDevelopmentEnvironments(c *gin.Context) {
	teamID := scopeFrom(c).ActiveTeamID
	if teamID == nil {
		writeError(c, http.StatusBadRequest, "TEAM_CONTEXT_REQUIRED", "active team context is required")
		return
	}
	values, err := h.developmentEnvironments.ListDevelopmentEnvironments(c.Request.Context(), *teamID)
	if err != nil {
		writeError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "internal server error")
		return
	}
	result := make([]developmentEnvironmentDTO, 0, len(values))
	for _, value := range values {
		result = append(result, developmentEnvironmentDTO{ID: value.ID, TeamID: value.TeamID, OwnerUserID: value.OwnerUserID, Scope: value.Scope, Slug: value.Slug, Name: value.Name, Description: value.Description, CreatedAt: value.CreatedAt})
	}
	writeSuccess(c, http.StatusOK, result)
}

func (h handlers) listDevelopmentEnvironmentVersions(c *gin.Context) {
	teamID := scopeFrom(c).ActiveTeamID
	id, err := commandPathID(c.Param("environment_id"))
	if err != nil || teamID == nil {
		writeError(c, http.StatusBadRequest, "INVALID_COMMAND", "command is invalid")
		return
	}
	value, err := h.developmentEnvironments.FindDevelopmentEnvironment(c.Request.Context(), id)
	if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && !value.VisibleTo(*teamID)) {
		writeError(c, http.StatusNotFound, command.CodeDevelopmentEnvironmentNotFound, "development environment is not found")
		return
	}
	if err != nil {
		writeError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "internal server error")
		return
	}
	versions, err := h.developmentEnvironments.ListDevelopmentEnvironmentVersions(c.Request.Context(), id)
	if err != nil {
		writeError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "internal server error")
		return
	}
	result := make([]developmentEnvironmentVersionDTO, 0, len(versions))
	for _, version := range versions {
		result = append(result, developmentEnvironmentVersionDTO{ID: version.ID, EnvironmentID: version.EnvironmentID, Name: version.Name, Configuration: version.Configuration, Status: "registered", CreatedByUserID: version.CreatedByUserID, CreatedAt: version.CreatedAt})
	}
	writeSuccess(c, http.StatusOK, result)
}

type createDevelopmentEnvironmentRequest struct {
	Slug        string `json:"slug"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

func (h handlers) getDevelopmentEnvironmentVersion(c *gin.Context) {
	teamID := scopeFrom(c).ActiveTeamID
	id, err := commandPathID(c.Param("version_id"))
	if err != nil || teamID == nil {
		writeError(c, http.StatusBadRequest, "INVALID_COMMAND", "command is invalid")
		return
	}
	version, err := h.developmentEnvironments.FindDevelopmentEnvironmentVersion(c.Request.Context(), id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		writeError(c, http.StatusNotFound, command.CodeDevelopmentEnvironmentVersionNotFound, "development environment version is not found")
		return
	}
	if err != nil {
		writeError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "internal server error")
		return
	}
	environment, err := h.developmentEnvironments.FindDevelopmentEnvironment(c.Request.Context(), version.EnvironmentID)
	if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && !environment.VisibleTo(*teamID)) {
		writeError(c, http.StatusNotFound, command.CodeDevelopmentEnvironmentVersionNotFound, "development environment version is not found")
		return
	}
	if err != nil {
		writeError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "internal server error")
		return
	}
	writeSuccess(c, http.StatusOK, developmentEnvironmentVersionDTO{ID: version.ID, EnvironmentID: version.EnvironmentID, Name: version.Name, Configuration: version.Configuration, Status: "registered", CreatedByUserID: version.CreatedByUserID, CreatedAt: version.CreatedAt})
}

func (h handlers) createDevelopmentEnvironment(c *gin.Context) {
	var input createDevelopmentEnvironmentRequest
	if decodeCommand(c, &input) != nil {
		writeError(c, http.StatusBadRequest, "INVALID_COMMAND", "command is invalid")
		return
	}
	teamID, environmentScope, err := environmentCommandScope(c)
	if err != nil {
		writeError(c, http.StatusBadRequest, "INVALID_COMMAND", "command is invalid")
		return
	}
	op, err := h.developmentEnvironmentCommands.CreateDevelopmentEnvironment(c.Request.Context(), command.Actor{UserID: sessionFrom(c).User.ID, Scope: scopeFrom(c)}, idempotencyKeyFrom(c), command.CreateDevelopmentEnvironment{TeamID: teamID, Scope: environmentScope, Slug: input.Slug, Name: input.Name, Description: input.Description})
	if writeCommandError(c, err) {
		return
	}
	writeSuccess(c, http.StatusOK, operationDTO{OperationID: op.ID.String()})
}

type createDevelopmentEnvironmentVersionRequest struct {
	Name string `json:"name"`
	devenvironment.Configuration
}

func (h handlers) createDevelopmentEnvironmentVersion(c *gin.Context) {
	var input createDevelopmentEnvironmentVersionRequest
	if decodeCommand(c, &input) != nil {
		writeError(c, http.StatusBadRequest, "INVALID_COMMAND", "command is invalid")
		return
	}
	teamID, _, err := environmentCommandScope(c)
	if err != nil {
		writeError(c, http.StatusBadRequest, "INVALID_COMMAND", "command is invalid")
		return
	}
	id, err := commandPathID(c.Param("environment_id"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "INVALID_COMMAND", "command is invalid")
		return
	}
	op, err := h.developmentEnvironmentCommands.CreateDevelopmentEnvironmentVersion(c.Request.Context(), command.Actor{UserID: sessionFrom(c).User.ID, Scope: scopeFrom(c)}, idempotencyKeyFrom(c), command.CreateDevelopmentEnvironmentVersion{TeamID: teamID, EnvironmentID: id, Name: input.Name, Configuration: input.Configuration})
	if credentialCommandError(c, err) {
		return
	}
	writeSuccess(c, http.StatusOK, operationDTO{OperationID: op.ID.String()})
}

func environmentCommandScope(c *gin.Context) (uuid.UUID, devenvironment.Scope, error) {
	if c.Param("team_id") == "" {
		return uuid.Nil, devenvironment.ScopePlatform, nil
	}
	id, err := commandPathID(c.Param("team_id"))
	return id, devenvironment.ScopeUser, err
}
