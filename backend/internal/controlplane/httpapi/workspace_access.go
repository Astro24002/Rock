package httpapi

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"rock/internal/controlplane/workspaceaccess"
)

func (h handlers) workspaceIDETicket(c *gin.Context) {
	teamID := scopeFrom(c).ActiveTeamID
	projectID, projectErr := commandPathID(c.Param("project_id"))
	workspaceID, workspaceErr := commandPathID(c.Param("workspace_id"))
	if teamID == nil || projectErr != nil || workspaceErr != nil {
		writeError(c, http.StatusBadRequest, "INVALID_COMMAND", "invalid Workspace identity")
		return
	}
	if h.workspaceAccess == nil {
		writeError(c, http.StatusServiceUnavailable, "WORKSPACE_CONNECTION_NOT_READY", "Workspace gateway is not configured")
		return
	}
	session := sessionFrom(c)
	ticket, err := h.workspaceAccess.Issue(c.Request.Context(), session.User.ID, *teamID, projectID, workspaceID, session.Principal.ExpiresAt)
	c.Header("Cache-Control", "no-store")
	c.Header("Referrer-Policy", "no-referrer")
	switch {
	case errors.Is(err, workspaceaccess.ErrDenied):
		writeError(c, http.StatusForbidden, "WORKSPACE_ACCESS_DENIED", "Workspace access is denied")
	case errors.Is(err, gorm.ErrRecordNotFound):
		writeError(c, http.StatusNotFound, "WORKSPACE_NOT_FOUND", "Workspace is not found")
	case errors.Is(err, workspaceaccess.ErrNotReady):
		writeError(c, http.StatusConflict, "WORKSPACE_CONNECTION_NOT_READY", "Workspace gateway is not ready")
	case errors.Is(err, workspaceaccess.ErrInvalidCredential):
		writeError(c, http.StatusUnauthorized, "INVALID_IDENTITY_TOKEN", "identity token has expired")
	case err != nil:
		writeError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "internal server error")
	default:
		writeSuccess(c, http.StatusOK, ticket)
	}
}
