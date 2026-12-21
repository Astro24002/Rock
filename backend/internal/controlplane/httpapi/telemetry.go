package httpapi

import (
	"context"
	"errors"
	"net/url"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"rock/internal/controlplane/delivery"
	"rock/internal/controlplane/persistence"
)

type TelemetryQueries interface {
	QueryTelemetry(context.Context, persistence.TelemetryRequest) (persistence.TelemetryWindow, error)
}

func (h handlers) telemetryWindow(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	binding, err := commandPathID(c.Param("binding_id"))
	q, parseErr := url.ParseQuery(c.Request.URL.RawQuery)
	minutes := 15
	valid := parseErr == nil && err == nil && binding != uuid.Nil
	for key, values := range q {
		if len(values) != 1 {
			valid = false
			break
		}
		switch key {
		case "minutes":
			minutes = map[string]int{"15": 15, "60": 60, "360": 360}[values[0]]
			valid = valid && minutes != 0
		case "logs":
			valid = valid && (values[0] == "true" || values[0] == "false")
		default:
			valid = false
		}
	}
	if !valid {
		writeError(c, 400, "INVALID_TELEMETRY_QUERY", "观测查询参数无效")
		return
	}
	s := scopeFrom(c)
	logs := q.Get("logs") == "true"
	if s.ActiveTeamID == nil || s.MembershipID == nil || s.MembershipRole == nil || (logs && !s.MembershipRole.CanDeliver()) {
		writeError(c, 403, "TELEMETRY_DENIED", "无权读取该观测数据")
		return
	}
	if h.telemetry == nil {
		writeError(c, 503, "TELEMETRY_UNAVAILABLE", "观测服务不可用")
		return
	}
	result, err := h.telemetry.QueryTelemetry(c.Request.Context(), persistence.TelemetryRequest{TeamID: *s.ActiveTeamID, BindingID: binding, ActorID: s.ActorUserID, MembershipID: *s.MembershipID, Minutes: minutes, Logs: logs})
	switch {
	case err == nil:
		writeSuccess(c, 200, result)
	case errors.Is(err, delivery.ErrProtected):
		writeError(c, 403, "TELEMETRY_DENIED", "无权读取该观测数据")
	case errors.Is(err, gorm.ErrRecordNotFound):
		writeError(c, 404, "BINDING_NOT_FOUND", "环境绑定不存在")
	default:
		writeError(c, 503, "TELEMETRY_UNAVAILABLE", "观测服务不可用")
	}
}
