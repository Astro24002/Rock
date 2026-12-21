package httpapi

import (
	"errors"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"rock/internal/controlplane/command"
	"rock/internal/controlplane/delivery"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/projectci"
	"rock/internal/controlplane/team"
)

func (h handlers) deploymentVerification(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if h.appQueries == nil || h.appCommands == nil {
		writeError(c, 503, "UNAVAILABLE", "验证服务不可用")
		return
	}
	id, err := commandPathID(c.Param("deployment_id"))
	if err != nil || id == uuid.Nil {
		writeError(c, 400, "INVALID_ID", "部署标识无效")
		return
	}
	ctx, scope := c.Request.Context(), scopeFrom(c)
	if c.Request.Method == "GET" {
		status, err := h.appQueries.DeploymentVerification(ctx, *scope.ActiveTeamID, id, time.Now().UTC())
		if !applicationError(c, err) {
			writeSuccess(c, 200, status)
		}
		return
	}
	var body struct {
		Version int `json:"policy_version"`
	}
	if decodeCommand(c, &body) != nil || body.Version < 1 {
		writeError(c, 400, "INVALID_POLICY", "联合验证策略版本无效")
		return
	}
	op, err := h.appCommands.VerifyDeployment(ctx, command.Actor{UserID: scope.ActorUserID, Scope: scope}, idempotencyKeyFrom(c), command.VerifyDeployment{TeamID: *scope.ActiveTeamID, DeploymentID: id, PolicyVersion: body.Version})
	switch {
	case errors.Is(err, projectci.ErrNotConfigured):
		writeError(c, 409, "ARGO_NOT_CONFIGURED", "平台尚未启用 Argo")
	case errors.Is(err, delivery.ErrConflict) || op.Status == operation.StatusFailed:
		writeError(c, 409, "JOINT_CONFLICT", "请检查当前测试部署、观测、策略及正在执行的验证。")
	case err != nil:
		applicationError(c, err)
	default:
		writeSuccess(c, 202, gin.H{"operation_id": op.ID, "verification_id": op.ID})
	}
}

func (h handlers) promotionPreview(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if h.appQueries == nil {
		writeError(c, 503, "UNAVAILABLE", "预演服务不可用")
		return
	}
	id, err := commandPathID(c.Param("deployment_id"))
	var in delivery.PromotionRequest
	if err != nil || id == uuid.Nil || decodeCommand(c, &in) != nil {
		applicationError(c, delivery.ErrInvalid)
		return
	}
	result, err := h.appQueries.PreviewPromotion(c.Request.Context(), *scopeFrom(c).ActiveTeamID, id, in, time.Now().UTC())
	if !applicationError(c, err) {
		writeSuccess(c, 200, result)
	}
}

func (h handlers) inspectDeployment(c *gin.Context, p *delivery.Plan) error {
	scope := scopeFrom(c)
	role := scope.MembershipRole
	if role == nil || !(p.AllowDirect() && role.CanDeploy(p.AccessLevel) || p.ApprovedStaging() && role.Has(team.RoleRelease) && scope.ActorUserID == p.Approval.Publisher) {
		return delivery.ErrProtected
	}
	return h.projectCIAccess.InspectPlan(c.Request.Context(), p)
}

func (h handlers) deploymentPlan(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if h.appQueries == nil || h.projectCIAccess == nil {
		writeError(c, 503, "UNAVAILABLE", "预演服务不可用")
		return
	}
	id, err := commandPathID(c.Param("binding_id"))
	var in delivery.PlanRequest
	if err != nil || decodeCommand(c, &in) != nil || strings.HasSuffix(c.FullPath(), "/maintenance-plan") != (in.Maintenance != nil) || in.Maintenance != nil && !in.ValidMaintenance() {
		applicationError(c, delivery.ErrInvalid)
		return
	}
	ctx, team := c.Request.Context(), *scopeFrom(c).ActiveTeamID
	p, err := h.appQueries.PreviewDeployment(ctx, team, id, in, time.Now().UTC())
	if applicationError(c, err) {
		return
	}
	err = h.inspectDeployment(c, &p)
	if applicationError(c, err) {
		return
	}
	if !time.Now().Before(p.ExpiresAt) {
		applicationError(c, delivery.ErrConflict)
		return
	}
	writeSuccess(c, 200, gin.H{"plan": p, "plan_hash": delivery.Hash(p), "execution_enabled": h.directDeployments})
}

func (h handlers) requestDeployment(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if h.appCommands == nil || h.appQueries == nil || h.projectCIAccess == nil {
		writeError(c, 503, "UNAVAILABLE", "部署服务不可用")
		return
	}
	id, err := commandPathID(c.Param("binding_id"))
	var req delivery.Request
	if err != nil || decodeCommand(c, &req) != nil || strings.HasSuffix(c.FullPath(), "/rollbacks") != (req.RestoreFrom != nil) ||
		strings.HasSuffix(c.FullPath(), "/maintenance") != (req.Maintenance != nil) ||
		req.Maintenance != nil && (!req.ValidMaintenance() || req.ExitPlan != "" || req.RollbackSafety != "" || strings.TrimSpace(req.Reason) == "") {
		applicationError(c, delivery.ErrInvalid)
		return
	}
	ctx, scope, key := c.Request.Context(), scopeFrom(c), idempotencyKeyFrom(c)
	team := *scope.ActiveTeamID
	var p delivery.Plan
	_, err = h.appQueries.FindOperationByIdempotency(ctx, scope.ActorUserID, key)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		if !h.directDeployments {
			writeError(c, 403, "DIRECT_DISABLED", "当前仅开放部署预演。")
			return
		}
		now := time.Now().UTC()
		if !req.ExpiresAt.After(now) || req.ExpiresAt.After(now.Add(5*time.Minute)) {
			applicationError(c, delivery.ErrConflict)
			return
		}
		p, err = h.appQueries.PreviewDeployment(ctx, team, id, req.PlanRequest, now)
		if err == nil {
			err = h.inspectDeployment(c, &p)
		}
	}
	if applicationError(c, err) {
		return
	}
	op, err := h.appCommands.RequestDeployment(ctx, command.Actor{UserID: scope.ActorUserID, Scope: scope}, key, command.RequestDeployment{TeamID: team, BindingID: id, Request: req}, p)
	if applicationError(c, err) {
		return
	}
	if op.Status != operation.StatusSucceeded {
		applicationError(c, delivery.ErrConflict)
		return
	}
	writeSuccess(c, 202, gin.H{"operation_id": op.ID, "deployment_id": op.ID})
}

func (h handlers) deploymentFeed(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if h.appQueries == nil {
		writeError(c, 503, "UNAVAILABLE", "发布服务不可用")
		return
	}
	items, err := h.appQueries.DeploymentFeed(c.Request.Context(), *scopeFrom(c).ActiveTeamID)
	if !applicationError(c, err) {
		writeSuccess(c, 200, items)
	}
}

func (h handlers) deploymentHistory(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if h.appQueries == nil {
		writeError(c, 503, "UNAVAILABLE", "部署记录不可用")
		return
	}
	ctx, team := c.Request.Context(), *scopeFrom(c).ActiveTeamID
	if param := c.Param("binding_id"); param != "" {
		id, err := commandPathID(param)
		if err != nil {
			applicationError(c, delivery.ErrInvalid)
			return
		}
		items, err := h.appQueries.ListDeployments(ctx, team, id)
		if !applicationError(c, err) {
			writeSuccess(c, 200, items)
		}
		return
	}
	id, err := commandPathID(c.Param("deployment_id"))
	if err != nil {
		applicationError(c, delivery.ErrInvalid)
		return
	}
	d, events, err := h.appQueries.DeploymentDetail(ctx, team, id)
	if !applicationError(c, err) {
		writeSuccess(c, 200, gin.H{"deployment": d, "events": events})
	}
}

func (h handlers) bindings(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if h.appQueries == nil || h.appCommands == nil || h.projectCIAccess == nil {
		writeError(c, 503, "UNAVAILABLE", "绑定服务不可用")
		return
	}
	ctx, scope := c.Request.Context(), scopeFrom(c)
	teamID := *scope.ActiveTeamID
	input := command.ConfigureBinding{TeamID: teamID}
	var err error
	if raw := c.Param("app_id"); raw != "" {
		input.ApplicationID, err = commandPathID(raw)
	} else {
		input.BindingID, err = commandPathID(c.Param("binding_id"))
	}
	if err != nil {
		applicationError(c, delivery.ErrInvalid)
		return
	}
	if c.Request.Method == "GET" {
		items, err := h.appQueries.ListBindings(ctx, teamID, input.ApplicationID)
		if !applicationError(c, err) {
			writeSuccess(c, 200, items)
		}
		return
	}
	var body delivery.Setup
	if decodeCommand(c, &body) != nil || !body.Resources.Valid() || body.TargetID == uuid.Nil || body.EnvironmentID == uuid.Nil {
		applicationError(c, delivery.ErrInvalid)
		return
	}
	if input.BindingID == uuid.Nil {
		if body.ApplicationID != uuid.Nil && body.ApplicationID != input.ApplicationID {
			applicationError(c, delivery.ErrInvalid)
			return
		}
		body.ApplicationID = input.ApplicationID
	}
	input.Setup = body
	// RunCommand checks the original command hash even if the target is offline.
	key := idempotencyKeyFrom(c)
	var identity delivery.Identity
	_, err = h.appQueries.FindOperationByIdempotency(ctx, scope.ActorUserID, key)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		identity, err = h.projectCIAccess.TargetIdentity(ctx, teamID, body)
	}
	if applicationError(c, err) {
		return
	}
	op, err := h.appCommands.ConfigureBinding(ctx, command.Actor{UserID: scope.ActorUserID, Scope: scope}, key, input, identity)
	if applicationError(c, err) {
		return
	}
	if op.Status != operation.StatusSucceeded {
		applicationError(c, delivery.ErrConflict)
		return
	}
	id := input.BindingID
	if id == uuid.Nil {
		id = op.ID
	}
	writeSuccess(c, 200, gin.H{"operation_id": op.ID, "binding_id": id, "version": body.ExpectedVersion + 1})
}
