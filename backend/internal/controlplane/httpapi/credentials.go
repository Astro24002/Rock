package httpapi

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"rock/internal/controlplane/aimodel"
	"rock/internal/controlplane/command"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/operation"
)

type CredentialQueries interface {
	ListCredentials(context.Context, uuid.UUID, uuid.UUID, time.Time) ([]credential.Metadata, error)
}
type CredentialCommands interface {
	RegisterCredential(context.Context, command.Actor, string, command.RegisterCredential) (operation.Operation, error)
	RevokeCredential(context.Context, command.Actor, string, command.RevokeCredential) (operation.Operation, error)
}

func (h handlers) listCredentials(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	teamID := scopeFrom(c).ActiveTeamID
	if teamID == nil {
		writeError(c, 400, "INVALID_TEAM_CONTEXT", "invalid team context")
		return
	}
	if h.credentials == nil {
		writeError(c, 503, "CREDENTIALS_UNAVAILABLE", "credential service unavailable")
		return
	}
	values, err := h.credentials.ListCredentials(c.Request.Context(), sessionFrom(c).User.ID, *teamID, time.Now().UTC())
	if errors.Is(err, credential.ErrDenied) {
		writeError(c, 403, "TEAM_ACCESS_DENIED", "team access denied")
		return
	}
	if err != nil {
		writeError(c, 500, "INTERNAL_ERROR", "internal server error")
		return
	}
	writeSuccess(c, http.StatusOK, values)
}
func credentialCommandError(c *gin.Context, err error) bool {
	switch {
	case errors.Is(err, aimodel.ErrNotFound), errors.Is(err, aimodel.ErrUnverified), errors.Is(err, aimodel.ErrNameExists), errors.Is(err, aimodel.ErrInProgress):
		return modelError(c, err)
	case errors.Is(err, credential.ErrUnavailable):
		writeError(c, 503, "CREDENTIALS_UNAVAILABLE", "credential encryption is not configured")
	case errors.Is(err, credential.ErrNameExists):
		writeError(c, 409, "CREDENTIAL_NAME_EXISTS", "credential name already exists for this owner")
	case errors.Is(err, credential.ErrNotFound):
		writeError(c, 404, "CREDENTIAL_NOT_FOUND", "active credential not found")
	default:
		return writeCommandError(c, err)
	}
	return true
}
func (h handlers) registerCredential(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if h.credentialCommands == nil {
		writeError(c, 503, "CREDENTIALS_UNAVAILABLE", "credential service unavailable")
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 32768)
	var body struct {
		Name      string          `json:"name"`
		Kind      credential.Kind `json:"kind"`
		Endpoint  string          `json:"endpoint"`
		Username  string          `json:"username"`
		Ownership string          `json:"ownership"`
		Secret    string          `json:"secret"`
	}
	if decodeCommand(c, &body) != nil {
		writeError(c, 400, "INVALID_COMMAND", "invalid credential input")
		return
	}
	teamID, err := commandPathID(c.Param("team_id"))
	if err != nil {
		writeError(c, 400, "INVALID_COMMAND", "invalid credential input")
		return
	}
	op, err := h.credentialCommands.RegisterCredential(c.Request.Context(), command.Actor{UserID: sessionFrom(c).User.ID, Scope: scopeFrom(c)}, idempotencyKeyFrom(c), command.RegisterCredential{TeamID: teamID, Name: body.Name, Kind: body.Kind, Endpoint: body.Endpoint, Username: body.Username, Ownership: body.Ownership, Secret: body.Secret})
	body.Secret = ""
	if credentialCommandError(c, err) {
		return
	}
	writeSuccess(c, 200, operationDTO{OperationID: op.ID.String()})
}
func (h handlers) revokeCredential(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if h.credentialCommands == nil {
		writeError(c, 503, "CREDENTIALS_UNAVAILABLE", "credential service unavailable")
		return
	}
	id, err := commandPathID(c.Param("credential_id"))
	teamID, tErr := commandPathID(c.Param("team_id"))
	var body struct{}
	if err != nil || tErr != nil || decodeCommand(c, &body) != nil {
		writeError(c, 400, "INVALID_COMMAND", "invalid credential input")
		return
	}
	op, err := h.credentialCommands.RevokeCredential(c.Request.Context(), command.Actor{UserID: sessionFrom(c).User.ID, Scope: scopeFrom(c)}, idempotencyKeyFrom(c), command.RevokeCredential{TeamID: teamID, CredentialID: id})
	if credentialCommandError(c, err) {
		return
	}
	writeSuccess(c, 200, operationDTO{OperationID: op.ID.String()})
}
