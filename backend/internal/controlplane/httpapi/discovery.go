package httpapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/delivery"
	"rock/internal/controlplane/team"
)

type DiscoveryStore interface {
	PreviewDiscovery(context.Context, delivery.DiscoveryActor, uuid.UUID) (delivery.DiscoveryPreview, error)
	ListDiscoveryImports(context.Context, delivery.DiscoveryActor) ([]delivery.DiscoveryImport, error)
	ImportDiscovery(context.Context, delivery.DiscoveryActor, string, delivery.DiscoveryRequest) (delivery.DiscoveryImport, error)
	RemoveDiscoveryImport(context.Context, delivery.DiscoveryActor, string, uuid.UUID) error
	Handover(context.Context, delivery.DiscoveryActor, string, uuid.UUID, delivery.HandoverRequest) (delivery.Handover, error)
}

func (h handlers) discovery(action string) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		s := scopeFrom(c)
		if s.ActiveTeamID == nil || s.MembershipID == nil || s.MembershipRole == nil || !s.MembershipRole.Has(team.RoleAdmin) {
			writeError(c, 403, "TEAM_ADMIN_REQUIRED", "仅团队管理员可操作")
			return
		}
		if h.discoveryStore == nil {
			writeError(c, 503, "UNAVAILABLE", "资源发现服务不可用")
			return
		}
		ctx := c.Request.Context()
		a := delivery.DiscoveryActor{TeamID: *s.ActiveTeamID, UserID: s.ActorUserID, MembershipID: *s.MembershipID}
		var result any = gin.H{}
		var err error
		switch action {
		case "preview":
			id, e := commandPathID(c.Param("target_id"))
			if e != nil || c.Request.URL.RawQuery != "read_only=true" {
				err = delivery.ErrInvalid
				break
			}
			result, err = h.discoveryStore.PreviewDiscovery(ctx, a, id)
		case "list":
			result, err = h.discoveryStore.ListDiscoveryImports(ctx, a)
		case "import":
			var in delivery.DiscoveryRequest
			c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
			if decodeCommand(c, &in) != nil || !in.Valid() {
				err = delivery.ErrInvalid
				break
			}
			result, err = h.discoveryStore.ImportDiscovery(ctx, a, idempotencyKeyFrom(c), in)
		case "handover", "approve":
			id, e := commandPathID(c.Param("import_id"))
			var in delivery.HandoverRequest
			c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1024)
			if e != nil || decodeCommand(c, &in) != nil || !in.Valid(action == "approve") {
				writeError(c, 400, "INVALID_HANDOVER", "请确认移交并核对计划摘要")
				return
			}
			result, err = h.discoveryStore.Handover(ctx, a, idempotencyKeyFrom(c), id, in)
			switch {
			case errors.Is(err, delivery.ErrProtected):
				writeError(c, 403, "HANDOVER_FORBIDDEN", "仅限普通非生产环境，申请与确认需要两名不同的有效团队管理员")
				return
			case errors.Is(err, delivery.ErrInvalid):
				writeError(c, 400, "INVALID_HANDOVER_IMAGE", "所有容器镜像必须使用完整仓库路径和固定的 sha256 摘要，不带标签")
				return
			case errors.Is(err, delivery.ErrConflict):
				writeError(c, 409, "HANDOVER_CONFLICT", "移交条件不满足，请复核资源归属、镜像仓库、写入权和计划有效期")
				return
			}
		case "remove":
			id, e := commandPathID(c.Param("import_id"))
			if e != nil {
				err = delivery.ErrInvalid
				break
			}
			err = h.discoveryStore.RemoveDiscoveryImport(ctx, a, idempotencyKeyFrom(c), id)
		default:
			err = delivery.ErrInvalid
		}
		switch {
		case err == nil:
			writeSuccess(c, 200, result)
		case errors.Is(err, delivery.ErrInvalid):
			writeError(c, 400, "INVALID_DISCOVERY", "请核对只读确认、目标和所选资源")
		case errors.Is(err, delivery.ErrProtected):
			writeError(c, 403, "TEAM_ADMIN_REQUIRED", "管理员授权无效，请刷新身份")
		case errors.Is(err, gorm.ErrRecordNotFound):
			writeError(c, 404, "NOT_FOUND", "目标、应用或关联不存在")
		case errors.Is(err, delivery.ErrConflict):
			writeError(c, 409, "DISCOVERY_CONFLICT", "预览已变化、关联冲突或达到团队上限，请刷新核对")
		case errors.Is(err, credential.ErrClusterUnavailable):
			writeError(c, 502, "K8S_UNAVAILABLE", "只读发现失败，请核对目标、权限和响应大小")
		default:
			writeError(c, 503, "UNAVAILABLE", "资源发现服务不可用")
		}
	}
}
