package httpapi

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/team"
)

func deliveryTargets(role *team.Role, targets []credential.DeploymentTarget) any {
	if role != nil && role.Has(team.RoleAdmin) {
		return targets
	}
	items := make([]gin.H, 0, len(targets))
	for _, target := range targets {
		items = append(items, gin.H{"id": target.ID, "name": target.Name, "environment_id": target.EnvironmentID, "kind": target.Kind, "version": target.Version})
	}
	return items
}

func (h handlers) teamDelivery(action string) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		if h.projectCIAccess == nil {
			writeError(c, 503, "UNAVAILABLE", "部署管理服务不可用")
			return
		}
		ctx, team := c.Request.Context(), *scopeFrom(c).ActiveTeamID
		var id uuid.UUID
		var err error
		if param := c.Param("id"); param != "" {
			id, err = commandPathID(param)
			if err != nil {
				writeError(c, 400, "INVALID_COMMAND", "无效的记录标识")
				return
			}
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 120000)
		result := gin.H{}
		switch action {
		case "list":
			var targets []credential.DeploymentTarget
			result["environments"], targets, err = h.projectCIAccess.DeliveryCatalogue(ctx, team)
			result["targets"] = deliveryTargets(scopeFrom(c).MembershipRole, targets)
		case "environment":
			var body struct {
				Name, Protection string
				AccessLevel      string `json:"access_level"`
			}
			remove := c.Request.Method == http.MethodDelete
			if !remove && decodeCommand(c, &body) != nil {
				err = credential.ErrDeploymentInput
				break
			}
			err = h.projectCIAccess.WriteEnvironment(ctx, team, id, body.Name, body.Protection, body.AccessLevel, remove)
		case "target":
			if c.Request.Method == http.MethodDelete {
				err = h.projectCIAccess.DeleteTarget(ctx, team, id)
				break
			}
			var body struct {
				credential.DeploymentTarget
				Token string `json:"token"`
			}
			if decodeCommand(c, &body) != nil {
				err = credential.ErrDeploymentInput
				break
			}
			err = h.projectCIAccess.WriteTarget(ctx, team, id, body.DeploymentTarget, body.Token)
		case "check":
			err = h.projectCIAccess.CheckTarget(ctx, team, id)
		}
		switch {
		case err == nil:
			writeSuccess(c, 200, result)
		case errors.Is(err, credential.ErrDeploymentInput):
			writeError(c, 400, "INVALID_COMMAND", err.Error())
		case errors.Is(err, credential.ErrDeploymentConflict):
			writeError(c, 409, "CONFLICT", err.Error())
		case errors.Is(err, gorm.ErrRecordNotFound):
			writeError(c, 404, "NOT_FOUND", "环境或部署项不存在")
		case errors.Is(err, credential.ErrClusterUnavailable):
			writeError(c, 502, "K8S_UNAVAILABLE", "连接检查失败，请检查地址、证书、Token 和命名空间 Secret 权限。")
		default:
			writeError(c, 503, "UNAVAILABLE", "部署管理服务不可用")
		}
	}
}
