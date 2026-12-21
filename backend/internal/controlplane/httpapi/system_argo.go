package httpapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"rock/internal/controlplane/command"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/projectci"
)

type SystemArgoQueries interface {
	FindSystemArgoConfig(context.Context) (*projectci.ServerConfig, error)
}
type SystemArgoCommands interface {
	ConfigureSystemArgo(context.Context, command.Actor, string, command.ConfigureSystemArgo) (operation.Operation, error)
}

func (h handlers) getSystemArgo(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if h.systemArgoQueries == nil {
		writeError(c, 503, "ARGO_UNAVAILABLE", "Argo 配置服务暂不可用。")
		return
	}
	config, err := h.systemArgoQueries.FindSystemArgoConfig(c.Request.Context())
	if ciError(c, err) {
		return
	}
	writeSuccess(c, 200, gin.H{"configuration": config})
}

func (h handlers) configureSystemArgo(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if h.systemArgoCommands == nil {
		writeError(c, 503, "ARGO_UNAVAILABLE", "Argo 配置服务暂不可用。")
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 20000)
	var body struct {
		ExpectedVersion int    `json:"expected_version"`
		ServerURL       string `json:"server_url"`
		Namespace       string `json:"namespace"`
		Enabled         bool   `json:"enabled"`
		Token           string `json:"token"`
	}
	if decodeCommand(c, &body) != nil {
		writeError(c, 400, "INVALID_COMMAND", "Argo 系统配置无效。")
		return
	}
	op, err := h.systemArgoCommands.ConfigureSystemArgo(c.Request.Context(), command.Actor{UserID: sessionFrom(c).User.ID, Scope: scopeFrom(c)}, idempotencyKeyFrom(c), command.ConfigureSystemArgo{ExpectedVersion: body.ExpectedVersion, ServerURL: body.ServerURL, Namespace: body.Namespace, Enabled: body.Enabled, Token: body.Token})
	body.Token = ""
	if ciError(c, err) {
		return
	}
	writeSuccess(c, 200, operationDTO{OperationID: op.ID.String()})
}

func (h handlers) checkSystemArgo(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if h.projectCIAccess == nil || h.projectCIClient == nil {
		writeError(c, 503, "ARGO_UNAVAILABLE", "Argo 服务暂不可用。")
		return
	}
	var body struct{}
	if decodeCommand(c, &body) != nil {
		writeError(c, 400, "INVALID_COMMAND", "检查参数无效。")
		return
	}
	in, err := h.projectCIAccess.SystemArgoInput(c.Request.Context())
	defer clear(in.Token)
	if ciError(c, err) {
		return
	}
	if err := h.projectCIClient.CheckServer(c.Request.Context(), in); err != nil {
		if errors.Is(err, projectci.ErrRemoteMissing) {
			writeError(c, 404, "ARGO_NAMESPACE_NOT_FOUND", "Argo API 或命名空间不存在。")
			return
		}
		ciError(c, err)
		return
	}
	writeSuccess(c, 200, gin.H{"connected": true})
}
