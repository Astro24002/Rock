package httpapi

import (
	"errors"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"rock/internal/controlplane/delivery"
)

func (h handlers) runtimeItems(c *gin.Context) ([]delivery.Overview, bool) {
	c.Header("Cache-Control", "no-store")
	if h.appQueries == nil {
		writeError(c, 503, "RUNTIME_UNAVAILABLE", "运行状态服务不可用")
		return nil, false
	}
	var id uuid.UUID
	if raw := c.Param("binding_id"); raw != "" {
		var err error
		id, err = commandPathID(raw)
		if err != nil || id == uuid.Nil {
			writeError(c, 400, "INVALID_BINDING", "无效的环境绑定")
			return nil, false
		}
	}
	items, err := h.appQueries.RuntimeOverview(c.Request.Context(), *scopeFrom(c).ActiveTeamID, id, time.Now().UTC())
	if errors.Is(err, gorm.ErrRecordNotFound) {
		writeError(c, 404, "BINDING_NOT_FOUND", "环境绑定不存在")
		return nil, false
	}
	if err != nil {
		writeError(c, 503, "RUNTIME_UNAVAILABLE", "运行状态读取失败")
		return nil, false
	}
	return items, true
}

func (h handlers) runtimeOverview(c *gin.Context) {
	items, ok := h.runtimeItems(c)
	if !ok {
		return
	}
	if c.Param("binding_id") == "" {
		writeSuccess(c, 200, items)
		return
	}
	scope := scopeFrom(c)
	writeSuccess(c, 200, gin.H{"item": items[0], "logs_enabled": h.runtimeLogsEnabled && scope.MembershipRole != nil && scope.MembershipRole.CanDeliver()})
}

func (h handlers) runtimeLogs(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !h.runtimeLogsEnabled || h.projectCIAccess == nil {
		writeError(c, 403, "LOGS_DISABLED", "未开放实例日志")
		return
	}
	binding, e1 := commandPathID(c.Param("binding_id"))
	uid, e2 := commandPathID(c.Param("uid"))
	if e1 != nil || e2 != nil || uid == uuid.Nil || binding == uuid.Nil || c.Request.URL.RawQuery != "" {
		writeError(c, 400, "INVALID_INSTANCE", "实例参数无效")
		return
	}
	scope := scopeFrom(c)
	lines, err := h.projectCIAccess.RuntimeLogs(c.Request.Context(), *scope.ActiveTeamID, binding, uid, scope.ActorUserID)
	switch {
	case err == nil:
		writeSuccess(c, 200, gin.H{"content": lines})
	case errors.Is(err, delivery.ErrProtected):
		writeError(c, 403, "LOG_ACCESS_DENIED", "无权读取该日志")
	case errors.Is(err, delivery.ErrConflict), errors.Is(err, gorm.ErrRecordNotFound):
		writeError(c, 404, "INSTANCE_NOT_FOUND", "实例已变更或不存在")
	default:
		writeError(c, 503, "LOG_UNAVAILABLE", "实例日志暂不可用")
	}
}

func (h handlers) runtimeEvents(c *gin.Context) {
	items, ok := h.runtimeItems(c)
	if !ok {
		return
	}
	events, err := h.appQueries.RuntimeEvents(c.Request.Context(), *scopeFrom(c).ActiveTeamID, *items[0].BindingID)
	if err != nil {
		writeError(c, 503, "RUNTIME_UNAVAILABLE", "运行事件读取失败")
		return
	}
	writeSuccess(c, 200, events)
}

func (h handlers) runtimeEventDetail(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("event_id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(c, 400, "INVALID_EVENT", "无效的运行事件")
		return
	}
	items, ok := h.runtimeItems(c)
	if !ok {
		return
	}
	event, err := h.appQueries.RuntimeEventDetail(c.Request.Context(), *scopeFrom(c).ActiveTeamID, *items[0].BindingID, id)
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		writeError(c, 404, "EVENT_NOT_FOUND", "运行事件不存在")
	case err != nil:
		writeError(c, 503, "RUNTIME_UNAVAILABLE", "运行事件读取失败")
	default:
		writeSuccess(c, 200, event)
	}
}
