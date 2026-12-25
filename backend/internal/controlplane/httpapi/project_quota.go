package httpapi

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"rock/internal/controlplane/project"
)

func (h handlers) adminProjectQuota(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	id, err := commandPathID(c.Param("team_id"))
	if err != nil {
		writeError(c, 400, "INVALID_COMMAND", "无效的团队标识")
		return
	}
	if h.projects == nil {
		writeError(c, 503, "UNAVAILABLE", "项目服务不可用")
		return
	}
	var q project.Quota
	if c.Request.Method == http.MethodPut {
		var body struct {
			Total   *int `json:"total_limit"`
			Daily   *int `json:"daily_limit"`
			Monthly *int `json:"monthly_limit"`
		}
		if decodeCommand(c, &body) != nil || body.Total == nil || body.Daily == nil || body.Monthly == nil || *body.Total < 0 || *body.Daily < 0 || *body.Monthly < 0 || *body.Total > 2147483647 || *body.Daily > 2147483647 || *body.Monthly > 2147483647 {
			writeError(c, 400, "INVALID_COMMAND", "请填写三个有效的非负整数")
			return
		}
		q = project.Quota{Total: *body.Total, Daily: *body.Daily, Monthly: *body.Monthly}
		err = h.projects.SetProjectQuota(c.Request.Context(), id, q)
	} else {
		q, err = h.projects.ProjectQuota(c.Request.Context(), id)
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		writeError(c, 404, "TEAM_NOT_FOUND", "团队不存在。")
		return
	}
	if err != nil {
		writeError(c, 500, "QUOTA_UNAVAILABLE", "团队配额读取或保存失败")
		return
	}
	writeSuccess(c, 200, q)
}
