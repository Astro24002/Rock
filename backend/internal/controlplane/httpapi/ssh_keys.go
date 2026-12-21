package httpapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"rock/internal/controlplane/command"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/scope"
	"rock/internal/controlplane/sshkey"
	"rock/internal/controlplane/workspaceaccess"
)

type SSHKeyQueries interface {
	ListSSHKeys(context.Context, uuid.UUID) ([]sshkey.Key, error)
}
type SSHKeyCommands interface {
	RegisterSSHKey(context.Context, command.Actor, string, command.RegisterSSHKey) (operation.Operation, error)
	RevokeSSHKey(context.Context, command.Actor, string, command.RevokeSSHKey) (operation.Operation, error)
}

func sshKeyActor(c *gin.Context) command.Actor {
	return command.Actor{UserID: sessionFrom(c).User.ID, Scope: scope.RequestScope{ScopeType: scope.ScopePlatform, RequestID: c.GetString(contextRequestID)}}
}

func (h handlers) listSSHKeys(c *gin.Context) {
	if h.sshKeys == nil {
		writeError(c, 503, "SSH_UNAVAILABLE", "SSH key service unavailable")
		return
	}
	values, err := h.sshKeys.ListSSHKeys(c.Request.Context(), sessionFrom(c).User.ID)
	if err != nil {
		writeError(c, 500, "INTERNAL_ERROR", "internal server error")
		return
	}
	c.Header("Cache-Control", "no-store")
	writeSuccess(c, 200, values)
}
func (h handlers) registerSSHKey(c *gin.Context) {
	var input command.RegisterSSHKey
	if decodeCommand(c, &input) != nil {
		writeError(c, 400, "INVALID_COMMAND", "invalid public key")
		return
	}
	if h.sshKeyCommands == nil {
		writeError(c, 503, "SSH_UNAVAILABLE", "SSH key service unavailable")
		return
	}
	op, err := h.sshKeyCommands.RegisterSSHKey(c.Request.Context(), sshKeyActor(c), idempotencyKeyFrom(c), input)
	if errors.Is(err, persistence.ErrSSHKeyExists) {
		writeError(c, 409, "SSH_KEY_ALREADY_EXISTS", "public key already registered")
		return
	}
	if writeCommandError(c, err) {
		return
	}
	writeSuccess(c, 200, operationDTO{OperationID: op.ID.String()})
}
func (h handlers) revokeSSHKey(c *gin.Context) {
	id, err := commandPathID(c.Param("key_id"))
	var input struct{}
	if err != nil || decodeCommand(c, &input) != nil {
		writeError(c, 400, "INVALID_COMMAND", "invalid key identity")
		return
	}
	if h.sshKeyCommands == nil {
		writeError(c, 503, "SSH_UNAVAILABLE", "SSH key service unavailable")
		return
	}
	op, err := h.sshKeyCommands.RevokeSSHKey(c.Request.Context(), sshKeyActor(c), idempotencyKeyFrom(c), command.RevokeSSHKey{KeyID: id})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		writeError(c, 404, "SSH_KEY_NOT_FOUND", "active public key not found")
		return
	}
	if writeCommandError(c, err) {
		return
	}
	writeSuccess(c, 200, operationDTO{OperationID: op.ID.String()})
}
func (h handlers) workspaceSSHConnection(c *gin.Context) {
	teamID := scopeFrom(c).ActiveTeamID
	projectID, pErr := commandPathID(c.Param("project_id"))
	id, err := commandPathID(c.Param("workspace_id"))
	if teamID == nil || pErr != nil || err != nil {
		writeError(c, 400, "INVALID_COMMAND", "invalid Workspace identity")
		return
	}
	if h.workspaceAccess == nil {
		writeError(c, 503, "SSH_UNAVAILABLE", "SSH gateway unavailable")
		return
	}
	value, err := h.workspaceAccess.SSHConnection(c.Request.Context(), sessionFrom(c).User.ID, *teamID, projectID, id)
	c.Header("Cache-Control", "no-store")
	switch {
	case errors.Is(err, workspaceaccess.ErrDenied):
		writeError(c, 403, "WORKSPACE_ACCESS_DENIED", "Workspace access denied")
	case errors.Is(err, gorm.ErrRecordNotFound):
		writeError(c, 404, "WORKSPACE_NOT_FOUND", "Workspace not found")
	case errors.Is(err, workspaceaccess.ErrNotReady):
		writeError(c, 409, "SSH_CONNECTION_NOT_READY", "SSH gateway, environment or registered public key not ready")
	case err != nil:
		writeError(c, 500, "INTERNAL_ERROR", "internal server error")
	default:
		writeSuccess(c, http.StatusOK, value)
	}
}
