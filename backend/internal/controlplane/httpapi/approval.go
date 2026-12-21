package httpapi

import (
	"errors"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"rock/internal/controlplane/command"
	"rock/internal/controlplane/delivery"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/persistence"
)

func (h handlers) pendingReviews(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if h.appQueries == nil {
		writeError(c, 503, "UNAVAILABLE", "审批服务不可用")
		return
	}
	scope := scopeFrom(c)
	items, err := h.appQueries.PendingReviews(c.Request.Context(), *scope.ActiveTeamID, scope.ActorUserID, time.Now().UTC())
	if !applicationError(c, err) {
		writeSuccess(c, 200, items)
	}
}

func (h handlers) approvalPolicy(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	id, err := commandPathID(c.Param("id"))
	if err != nil || id == uuid.Nil {
		writeError(c, 400, "INVALID_ID", "环境标识无效")
		return
	}
	if h.appQueries == nil {
		writeError(c, 503, "UNAVAILABLE", "审批服务不可用")
		return
	}
	p, err := h.appQueries.ApprovalPolicy(c.Request.Context(), *scopeFrom(c).ActiveTeamID, id)
	if !applicationError(c, err) {
		writeSuccess(c, 200, p)
	}
}

func (h handlers) approvalList(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	id, err := commandPathID(c.Param("deployment_id"))
	if err != nil || id == uuid.Nil {
		writeError(c, 400, "INVALID_ID", "部署标识无效")
		return
	}
	if h.appQueries == nil {
		writeError(c, 503, "UNAVAILABLE", "审批服务不可用")
		return
	}
	items, err := h.appQueries.PromotionApprovals(c.Request.Context(), *scopeFrom(c).ActiveTeamID, id, time.Now().UTC())
	if !applicationError(c, err) {
		writeSuccess(c, 200, items)
	}
}

func (h handlers) approvalCommand(action string) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		if h.appCommands == nil {
			writeError(c, 503, "UNAVAILABLE", "审批服务不可用")
			return
		}
		scope := scopeFrom(c)
		in := delivery.ApprovalAction{TeamID: *scope.ActiveTeamID, Action: action}
		var err error
		switch action {
		case "policy":
			var b struct {
				Version   *int      `json:"version"`
				Publisher uuid.UUID `json:"publisher"`
				Reviewer  uuid.UUID `json:"reviewer"`
				Disable   bool      `json:"disable"`
			}
			in.SubjectID, err = commandPathID(c.Param("id"))
			if decodeCommand(c, &b) != nil || b.Version == nil || (!b.Disable && (b.Publisher == uuid.Nil || b.Reviewer == uuid.Nil)) || b.Disable && (b.Publisher != uuid.Nil || b.Reviewer != uuid.Nil) {
				writeError(c, 400, "INVALID_POLICY", "请指定发布人和审批人，或明确停用策略")
				return
			}
			in.Version, in.Publisher, in.Reviewer = *b.Version, b.Publisher, b.Reviewer
		case "request":
			var b struct {
				Target   delivery.PromotionRequest `json:"target"`
				PlanHash string                    `json:"plan_hash"`
				Reason   string                    `json:"reason"`
				Recovery string                    `json:"recovery"`
			}
			in.SubjectID, err = commandPathID(c.Param("deployment_id"))
			if decodeCommand(c, &b) != nil {
				writeError(c, 400, "INVALID_PLAN", "审批计划无效")
				return
			}
			in.Target, in.Hash, in.Reason, in.Recovery = b.Target, b.PlanHash, b.Reason, b.Recovery
		case "decision":
			var b struct {
				Decision   string `json:"decision"`
				ReviewHash string `json:"review_hash"`
				Comment    string `json:"comment"`
			}
			in.SubjectID, err = commandPathID(c.Param("approval_id"))
			if decodeCommand(c, &b) != nil || b.Decision != "approve" && b.Decision != "reject" {
				writeError(c, 400, "INVALID_DECISION", "审批决定无效")
				return
			}
			in.Action, in.Hash, in.Reason = b.Decision, b.ReviewHash, b.Comment
		}
		if err != nil || in.SubjectID == uuid.Nil {
			writeError(c, 400, "INVALID_ID", "审批对象无效")
			return
		}
		op, err := h.appCommands.PromotionApproval(c.Request.Context(), command.Actor{UserID: scope.ActorUserID, Scope: scope}, idempotencyKeyFrom(c), in)
		switch {
		case errors.Is(err, command.ErrInvalidCommand):
			writeError(c, 400, "INVALID_APPROVAL", "请核对人员、版本、原因和恢复方案")
		case errors.Is(err, delivery.ErrProtected):
			writeError(c, 403, "APPROVAL_DENIED", "审批权限不足，请检查目标环境的人员授权")
		case errors.Is(err, persistence.ErrOperationIdempotencyConflict):
			writeError(c, 409, "APPROVAL_CONFLICT", "同一请求已提交不同的审批内容，请刷新后重新核对")
		case errors.Is(err, delivery.ErrConflict) || err == nil && op.Status == operation.StatusFailed:
			writeError(c, 409, "APPROVAL_CONFLICT", "审批已处理、已失效或计划已变化，请刷新后重新核对")
		case err != nil:
			applicationError(c, err)
		default:
			writeSuccess(c, 200, gin.H{"operation_id": op.ID})
		}
	}
}
