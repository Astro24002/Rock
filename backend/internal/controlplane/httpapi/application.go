package httpapi

import (
	"context"
	"errors"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"rock/internal/controlplane/application"
	"rock/internal/controlplane/command"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/delivery"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/persistence"
)

type ApplicationQueries interface {
	DeploymentFeed(context.Context, uuid.UUID) ([]delivery.FeedEntry, error)
	PendingReviews(context.Context, uuid.UUID, uuid.UUID, time.Time) ([]persistence.PendingReview, error)
	ApprovalPolicy(context.Context, uuid.UUID, uuid.UUID) (delivery.ApprovalPolicy, error)
	PromotionApprovals(context.Context, uuid.UUID, uuid.UUID, time.Time) ([]delivery.PromotionApproval, error)
	DeploymentVerification(context.Context, uuid.UUID, uuid.UUID, time.Time) (persistence.JointStatus, error)
	RuntimeOverview(context.Context, uuid.UUID, uuid.UUID, time.Time) ([]delivery.Overview, error)
	RuntimeEvents(context.Context, uuid.UUID, uuid.UUID) ([]delivery.RuntimeEvent, error)
	RuntimeEventDetail(context.Context, uuid.UUID, uuid.UUID, int64) (delivery.RuntimeEvent, error)
	ListDeployments(context.Context, uuid.UUID, uuid.UUID) ([]delivery.DeploymentSummary, error)
	DeploymentDetail(context.Context, uuid.UUID, uuid.UUID) (delivery.Deployment, []delivery.Event, error)
	PreviewDeployment(context.Context, uuid.UUID, uuid.UUID, delivery.PlanRequest, time.Time) (delivery.Plan, error)
	PreviewPromotion(context.Context, uuid.UUID, uuid.UUID, delivery.PromotionRequest, time.Time) (delivery.PromotionPreview, error)
	FindOperationByIdempotency(context.Context, uuid.UUID, string) (operation.Operation, error)
	ListBindings(context.Context, uuid.UUID, uuid.UUID) ([]delivery.View, error)
	FindRelease(context.Context, uuid.UUID, uuid.UUID, int) (application.Release, error)
	ListApplications(context.Context, uuid.UUID, uuid.UUID, uuid.UUID) (application.Page, error)
	FindApplication(context.Context, uuid.UUID, uuid.UUID, int) (application.Application, error)
}
type ApplicationCommands interface {
	PromotionApproval(context.Context, command.Actor, string, delivery.ApprovalAction) (operation.Operation, error)
	VerifyDeployment(context.Context, command.Actor, string, command.VerifyDeployment) (operation.Operation, error)
	RequestDeployment(context.Context, command.Actor, string, command.RequestDeployment, delivery.Plan) (operation.Operation, error)
	ConfigureBinding(context.Context, command.Actor, string, command.ConfigureBinding, delivery.Identity) (operation.Operation, error)
	CreateRelease(context.Context, command.Actor, string, command.CreateRelease) (operation.Operation, error)
	SaveApplication(context.Context, command.Actor, string, command.SaveApplication) (operation.Operation, error)
}

func applicationError(c *gin.Context, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, delivery.ErrReplicaManaged):
		writeError(c, 409, "REPLICAS_MANAGED", "副本数由外部控制器管理，禁止覆盖。")
	case errors.Is(err, delivery.ErrRecoveryBlocked):
		writeError(c, 409, "RECOVERY_BLOCKED", "恢复需要同一绑定的历史成功版本，且后续变更均已确认可逆。请检查迁移、凭证及目标配置。")
	case errors.Is(err, delivery.ErrInvalid):
		writeError(c, 400, "BINDING_INVALID", "请检查环境、目标与资源配置。")
	case errors.Is(err, delivery.ErrProtected):
		writeError(c, 403, "ENVIRONMENT_PROTECTED", "当前环境未允许直接部署。")
	case errors.Is(err, delivery.ErrConflict), errors.Is(err, credential.ErrDeploymentConflict):
		writeError(c, 409, "BINDING_CONFLICT", "目标或配置已变更，或资源已由其他绑定管理。")
	case errors.Is(err, credential.ErrClusterUnavailable):
		writeError(c, 502, "CLUSTER_UNAVAILABLE", "无法核对集群资源，请检查连接、证书以及命名空间、Deployment、Service 和 HPA 的读取权限。")
	case errors.Is(err, application.ErrUnverified):
		writeError(c, 409, "UNVERIFIED_ORIGIN", "制品来源缺少当前有效的验证记录。")
	case errors.Is(err, application.ErrConflict), errors.Is(err, persistence.ErrOperationIdempotencyConflict):
		writeError(c, 409, "APPLICATION_CONFLICT", "应用已变更、归档或标识重复，请刷新后重试。")
	case errors.Is(err, application.ErrDependency):
		writeError(c, 400, "INVALID_DEPENDENCY", "组件依赖缺失、重复或存在环路。")
	case errors.Is(err, application.ErrSource), errors.Is(err, gorm.ErrRecordNotFound):
		writeError(c, 404, "APPLICATION_NOT_FOUND", "应用、版本或来源工程不存在。")
	case errors.Is(err, application.ErrInvalid):
		writeError(c, 400, "INVALID_APPLICATION", "应用或组件配置无效。")
	default:
		credentialCommandError(c, err)
	}
	return true
}

func (h handlers) release(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if h.appQueries == nil || h.appCommands == nil {
		writeError(c, 503, "UNAVAILABLE", "版本服务不可用")
		return
	}
	app, err := commandPathID(c.Param("app_id"))
	if err != nil {
		applicationError(c, application.ErrInvalid)
		return
	}
	scope := scopeFrom(c)
	teamID := *scope.ActiveTeamID
	ctx := c.Request.Context()
	if c.Request.Method == "POST" {
		var body struct {
			Version  int                     `json:"application_version"`
			Baseline *int                    `json:"baseline"`
			Changes  []application.Selection `json:"changes"`
		}
		if decodeCommand(c, &body) != nil || body.Baseline == nil {
			applicationError(c, application.ErrInvalid)
			return
		}
		input := command.CreateRelease{TeamID: teamID, ApplicationID: app, Version: body.Version, Baseline: *body.Baseline, Changes: body.Changes}
		op, err := h.appCommands.CreateRelease(ctx, command.Actor{UserID: scope.ActorUserID, Scope: scope}, idempotencyKeyFrom(c), input)
		if applicationError(c, err) {
			return
		}
		if op.Status != operation.StatusSucceeded {
			applicationError(c, application.ErrConflict)
			return
		}
		writeSuccess(c, 201, gin.H{"operation_id": op.ID, "release_id": op.ID, "revision": input.Baseline + 1})
		return
	}
	revision := 0
	if raw := c.Param("revision"); raw != "latest" {
		revision, err = strconv.Atoi(raw)
		if err != nil || revision < 1 {
			applicationError(c, application.ErrInvalid)
			return
		}
	}
	v, err := h.appQueries.FindRelease(ctx, teamID, app, revision)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		writeError(c, 404, "RELEASE_NOT_FOUND", "未找到发布版本。")
		return
	}
	if applicationError(c, err) {
		return
	}
	previous := application.Release{TeamID: teamID, ApplicationID: app}
	if v.Baseline > 0 {
		previous, err = h.appQueries.FindRelease(ctx, teamID, app, v.Baseline)
		if applicationError(c, err) {
			return
		}
	}
	changed, err := v.Changed(previous)
	if !applicationError(c, err) {
		writeSuccess(c, 200, gin.H{"release": v, "changed_components": changed})
	}
}

func (h handlers) applications(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if h.appQueries == nil {
		writeError(c, 503, "UNAVAILABLE", "应用服务不可用")
		return
	}
	teamID := *scopeFrom(c).ActiveTeamID
	if raw := c.Param("app_id"); raw != "" {
		id, err := commandPathID(raw)
		version, e := strconv.Atoi(c.DefaultQuery("version", "0"))
		if err != nil || e != nil || version < 0 {
			applicationError(c, application.ErrInvalid)
			return
		}
		a, err := h.appQueries.FindApplication(c.Request.Context(), teamID, id, version)
		if !applicationError(c, err) {
			writeSuccess(c, 200, a)
		}
		return
	}
	var cursor uuid.UUID
	if raw := c.Query("cursor"); raw != "" {
		var err error
		cursor, err = commandPathID(raw)
		if err != nil {
			applicationError(c, application.ErrInvalid)
			return
		}
	}
	var projectID uuid.UUID
	if raw := c.Query("project_id"); raw != "" {
		var err error
		projectID, err = commandPathID(raw)
		if err != nil {
			applicationError(c, application.ErrInvalid)
			return
		}
	}
	page, err := h.appQueries.ListApplications(c.Request.Context(), teamID, cursor, projectID)
	if !applicationError(c, err) {
		writeSuccess(c, 200, page)
	}
}

func (h handlers) saveApplication(c *gin.Context) {
	if h.appCommands == nil {
		writeError(c, 503, "UNAVAILABLE", "应用服务不可用")
		return
	}
	var input command.SaveApplication
	if decodeCommand(c, &input) != nil || input.TeamID != uuid.Nil || input.ApplicationID != uuid.Nil {
		applicationError(c, application.ErrInvalid)
		return
	}
	scope := scopeFrom(c)
	input.TeamID = *scope.ActiveTeamID
	if raw := c.Param("app_id"); raw != "" {
		var err error
		input.ApplicationID, err = commandPathID(raw)
		if err != nil {
			applicationError(c, application.ErrInvalid)
			return
		}
	}
	op, err := h.appCommands.SaveApplication(c.Request.Context(), command.Actor{UserID: scope.ActorUserID, Scope: scope}, idempotencyKeyFrom(c), input)
	if applicationError(c, err) {
		return
	}
	if op.Status != operation.StatusSucceeded {
		applicationError(c, application.ErrConflict)
		return
	}
	id := input.ApplicationID
	if id == uuid.Nil {
		id = op.ID
	}
	writeSuccess(c, 200, gin.H{"operation_id": op.ID, "application_id": id, "version": input.ExpectedVersion + 1})
}
