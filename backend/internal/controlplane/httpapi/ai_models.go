package httpapi

import (
	"context"
	"errors"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"rock/internal/controlplane/aimodel"
	"rock/internal/controlplane/command"
	"rock/internal/controlplane/operation"
)

type ModelQueries interface {
	ListModelProviders(context.Context, uuid.UUID, uuid.UUID) ([]aimodel.Provider, error)
	ListModelBindings(context.Context, uuid.UUID, uuid.UUID) ([]aimodel.Binding, error)
	FindModelBinding(context.Context, uuid.UUID, uuid.UUID, uuid.UUID) (aimodel.Binding, error)
	ListModelChecks(context.Context, uuid.UUID) ([]aimodel.Check, error)
}
type ModelCommands interface {
	CreateModelProvider(context.Context, command.Actor, string, command.CreateModelProvider) (operation.Operation, error)
	CreateModelBinding(context.Context, command.Actor, string, command.CreateModelBinding) (operation.Operation, error)
	CheckModelBinding(context.Context, command.Actor, string, command.CheckModelBinding) (operation.Operation, error)
}

func (h handlers) modelScope(c *gin.Context) (uuid.UUID, command.Actor, bool) {
	c.Header("Cache-Control", "no-store")
	if h.models == nil || h.modelCommands == nil {
		writeError(c, 503, "MODELS_UNAVAILABLE", "model service unavailable")
		return uuid.Nil, command.Actor{}, false
	}
	id, err := commandPathID(c.Param("team_id"))
	if err != nil {
		writeError(c, 400, "INVALID_COMMAND", "invalid team")
		return uuid.Nil, command.Actor{}, false
	}
	return id, command.Actor{UserID: sessionFrom(c).User.ID, Scope: scopeFrom(c)}, true
}
func modelError(c *gin.Context, err error) bool {
	switch {
	case errors.Is(err, aimodel.ErrNotFound):
		writeError(c, 404, "MODEL_CONFIGURATION_NOT_FOUND", "model configuration not found")
	case errors.Is(err, aimodel.ErrUnverified):
		writeError(c, 409, "MODEL_BINDING_UNVERIFIED", "model binding requires a passed check")
	case errors.Is(err, aimodel.ErrNameExists):
		writeError(c, 409, "MODEL_NAME_EXISTS", "model name already exists")
	case errors.Is(err, aimodel.ErrInProgress):
		writeError(c, 409, "MODEL_CHECK_IN_PROGRESS", "model check already in progress")
	default:
		return credentialCommandError(c, err)
	}
	return true
}
func (h handlers) listModelProviders(c *gin.Context) {
	id, a, ok := h.modelScope(c)
	if !ok {
		return
	}
	v, err := h.models.ListModelProviders(c.Request.Context(), id, a.UserID)
	if modelError(c, err) {
		return
	}
	writeSuccess(c, 200, v)
}
func (h handlers) listModelBindings(c *gin.Context) {
	id, a, ok := h.modelScope(c)
	if !ok {
		return
	}
	v, err := h.models.ListModelBindings(c.Request.Context(), id, a.UserID)
	if modelError(c, err) {
		return
	}
	writeSuccess(c, 200, v)
}
func (h handlers) listModelChecks(c *gin.Context) {
	id, a, ok := h.modelScope(c)
	if !ok {
		return
	}
	b, err := commandPathID(c.Param("binding_id"))
	if err != nil {
		writeError(c, 400, "INVALID_COMMAND", "invalid binding")
		return
	}
	if _, err = h.models.FindModelBinding(c.Request.Context(), id, b, a.UserID); modelError(c, err) {
		return
	}
	v, err := h.models.ListModelChecks(c.Request.Context(), b)
	if modelError(c, err) {
		return
	}
	writeSuccess(c, 200, v)
}
func (h handlers) createModelProvider(c *gin.Context) {
	id, a, ok := h.modelScope(c)
	if !ok {
		return
	}
	var body command.CreateModelProvider
	if decodeCommand(c, &body) != nil {
		writeError(c, 400, "INVALID_COMMAND", "invalid provider")
		return
	}
	body.TeamID = id
	op, err := h.modelCommands.CreateModelProvider(c.Request.Context(), a, idempotencyKeyFrom(c), body)
	if modelError(c, err) {
		return
	}
	writeSuccess(c, 200, operationDTO{OperationID: op.ID.String()})
}
func (h handlers) createModelBinding(c *gin.Context) {
	id, a, ok := h.modelScope(c)
	if !ok {
		return
	}
	var body command.CreateModelBinding
	if decodeCommand(c, &body) != nil {
		writeError(c, 400, "INVALID_COMMAND", "invalid binding")
		return
	}
	body.TeamID = id
	op, err := h.modelCommands.CreateModelBinding(c.Request.Context(), a, idempotencyKeyFrom(c), body)
	if modelError(c, err) {
		return
	}
	writeSuccess(c, 200, operationDTO{OperationID: op.ID.String()})
}
func (h handlers) checkModelBinding(c *gin.Context) {
	id, a, ok := h.modelScope(c)
	if !ok {
		return
	}
	var body struct {
		AuthorizeCredential bool `json:"authorize_credential"`
	}
	b, err := commandPathID(c.Param("binding_id"))
	if err != nil || decodeCommand(c, &body) != nil {
		writeError(c, 400, "INVALID_COMMAND", "invalid check")
		return
	}
	op, err := h.modelCommands.CheckModelBinding(c.Request.Context(), a, idempotencyKeyFrom(c), command.CheckModelBinding{TeamID: id, BindingID: b, AuthorizeCredential: body.AuthorizeCredential})
	if modelError(c, err) {
		return
	}
	writeSuccess(c, 200, operationDTO{OperationID: op.ID.String()})
}
