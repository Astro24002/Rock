package httpapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"rock/internal/controlplane/command"
	"rock/internal/controlplane/deploymentkey"
	"rock/internal/controlplane/operation"
)

type DeploymentKeyQueries interface {
	ListDeploymentKeys(context.Context) ([]deploymentkey.Key, error)
}
type DeploymentKeyCommands interface {
	GenerateDeploymentKey(context.Context, command.Actor, string, command.GenerateDeploymentKey) (operation.Operation, error)
	RevokeDeploymentKey(context.Context, command.Actor, string, command.RevokeDeploymentKey) (operation.Operation, error)
}

func (h handlers) listDeploymentKeys(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if h.deploymentKeys == nil {
		writeError(c, 503, "DEPLOYMENT_KEYS_UNAVAILABLE", "deployment keys unavailable")
		return
	}
	values, err := h.deploymentKeys.ListDeploymentKeys(c.Request.Context())
	if err != nil {
		writeError(c, 500, "INTERNAL_ERROR", "internal server error")
		return
	}
	if values == nil {
		values = []deploymentkey.Key{}
	}
	writeSuccess(c, 200, values)
}

func (h handlers) generateDeploymentKey(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if h.deploymentKeyCommands == nil {
		writeError(c, 503, "DEPLOYMENT_KEYS_UNAVAILABLE", "deployment keys unavailable")
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	var input command.GenerateDeploymentKey
	if decodeCommand(c, &input) != nil {
		writeError(c, 400, "INVALID_COMMAND", "invalid deployment key input")
		return
	}
	op, err := h.deploymentKeyCommands.GenerateDeploymentKey(c.Request.Context(), command.Actor{UserID: sessionFrom(c).User.ID, Scope: scopeFrom(c)}, idempotencyKeyFrom(c), input)
	if credentialCommandError(c, err) {
		return
	}
	writeSuccess(c, 200, gin.H{"operation_id": op.ID, "key_id": op.ID})
}

func (h handlers) revokeDeploymentKey(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if h.deploymentKeyCommands == nil {
		writeError(c, 503, "DEPLOYMENT_KEYS_UNAVAILABLE", "deployment keys unavailable")
		return
	}
	id, err := commandPathID(c.Param("key_id"))
	if err != nil {
		writeError(c, 400, "INVALID_COMMAND", "invalid deployment key")
		return
	}
	op, err := h.deploymentKeyCommands.RevokeDeploymentKey(c.Request.Context(), command.Actor{UserID: sessionFrom(c).User.ID, Scope: scopeFrom(c)}, idempotencyKeyFrom(c), command.RevokeDeploymentKey{KeyID: id})
	if errors.Is(err, command.ErrDeploymentKeyNotFound) {
		writeError(c, 404, "DEPLOYMENT_KEY_NOT_FOUND", "active deployment key not found")
		return
	}
	if credentialCommandError(c, err) {
		return
	}
	writeSuccess(c, 200, gin.H{"operation_id": op.ID})
}
