package httpapi

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/projectci"
)

func (h handlers) teamCredentialAction(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if h.projectCIAccess == nil {
		writeError(c, 503, "UNAVAILABLE", "凭证服务不可用")
		return
	}
	id, err := commandPathID(c.Param("credential_id"))
	if err != nil {
		writeError(c, 400, "INVALID_COMMAND", "凭证标识无效")
		return
	}
	ctx, team := c.Request.Context(), *scopeFrom(c).ActiveTeamID
	result := gin.H{}
	switch c.Request.Method {
	case http.MethodPut:
		var body struct{ Name, Endpoint, Username, Secret string }
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 32768)
		if decodeCommand(c, &body) != nil {
			writeError(c, 400, "INVALID_COMMAND", "凭证参数无效")
			return
		}
		err = h.projectCIAccess.EditTeamCredential(ctx, team, id, body.Name, body.Endpoint, body.Username, body.Secret)
	case http.MethodDelete:
		err = h.projectCIAccess.DeleteTeamCredential(ctx, team, id)
	default:
		var target string
		var body struct {
			TargetID uuid.UUID `json:"target_id"`
		}
		if decodeCommand(c, &body) != nil {
			writeError(c, 400, "INVALID_COMMAND", "请选择部署项")
			return
		}
		target, err = h.projectCIAccess.MapTeamCredential(ctx, team, id, body.TargetID)
		result["target"] = target
	}
	if err == nil {
		writeSuccess(c, 200, result)
		return
	}
	switch {
	case errors.Is(err, projectci.ErrInvalidCredentialEdit):
		writeError(c, 400, "INVALID_EDIT", err.Error())
	case errors.Is(err, credential.ErrClusterUnavailable):
		writeError(c, 503, "K8S_UNAVAILABLE", err.Error())
	case errors.Is(err, projectci.ErrNotConfigured):
		writeError(c, 409, "ARGO_NOT_CONFIGURED", "请先配置 Argo 命名空间")
	case errors.Is(err, credential.ErrNotFound), errors.Is(err, credential.ErrNameExists), errors.Is(err, credential.ErrUnavailable):
		credentialCommandError(c, err)
	default:
		writeError(c, 502, "CREDENTIAL_ACTION_FAILED", "操作失败，请检查存储、集群权限和 Secret 归属。")
	}
}
