package httpapi

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/team"
)

func registerTeamLifecycle(admin *gin.RouterGroup, h handlers) {
	repo, _ := h.accountDirectory.(*persistence.Repository)
	serve := func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		if repo == nil {
			writeError(c, 503, "TEAMS_UNAVAILABLE", "团队服务不可用。")
			return
		}
		id, err := commandPathID(c.Param("team_id"))
		if err != nil {
			writeError(c, 422, "INVALID_COMMAND", "无效的团队标识。")
			return
		}
		ctx := c.Request.Context()
		if c.Request.Method == http.MethodGet {
			stats, err := repo.TeamResources(ctx, id)
			if err != nil {
				teamChangeError(c, err, nil)
				return
			}
			writeSuccess(c, 200, stats)
			return
		}
		var input persistence.TeamChange
		if decodeCommand(c, &input) != nil {
			teamChangeError(c, persistence.ErrInvalidTeamChange, nil)
			return
		}
		result, err := repo.ChangeTeam(ctx, sessionFrom(c).User.ID, id, idempotencyKeyFrom(c), requestIDFrom(c), input, c.Request.Method == http.MethodDelete, h.clock.Now())
		if err != nil {
			teamChangeError(c, err, result.Blockers)
			return
		}
		writeSuccess(c, 200, result)
	}
	admin.GET("/teams/:team_id/resources", serve)
	admin.PATCH("/teams/:team_id", idempotencyKeyMiddleware(), platformCommandScopeMiddleware(), serve)
	admin.DELETE("/teams/:team_id", idempotencyKeyMiddleware(), platformCommandScopeMiddleware(), serve)
}

func teamChangeError(c *gin.Context, err error, blockers map[string]int64) {
	switch {
	case errors.Is(err, team.ErrPlatformRoleRequired):
		writeError(c, 403, "PLATFORM_ROLE_REQUIRED", "需要平台管理员权限。")
	case errors.Is(err, gorm.ErrRecordNotFound):
		writeError(c, 404, "TEAM_NOT_FOUND", "团队不存在。")
	case errors.Is(err, persistence.ErrInvalidTeamChange):
		writeError(c, 422, "INVALID_COMMAND", "请检查团队名称、备注、状态和版本。")
	case errors.Is(err, persistence.ErrTeamConflict):
		writeError(c, 409, "TEAM_VERSION_CONFLICT", "团队已变更，请刷新后重试。")
	case errors.Is(err, persistence.ErrOperationIdempotencyConflict):
		writeError(c, 409, "IDEMPOTENCY_CONFLICT", "该幂等键已用于其他请求。")
	case errors.Is(err, persistence.ErrTeamBlocked):
		c.Set(contextErrorCode, "TEAM_DELETE_BLOCKED")
		c.JSON(409, gin.H{"request_id": requestIDFrom(c), "error": gin.H{"code": "TEAM_DELETE_BLOCKED", "message": "请先处理以下团队关联项。", "blockers": blockers}})
	default:
		writeError(c, 503, "TEAMS_UNAVAILABLE", "暂时无法核实团队状态，请稍后重试。")
	}
}
