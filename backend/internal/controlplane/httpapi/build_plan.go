package httpapi

import (
	"context"
	"errors"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"rock/internal/controlplane/command"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/project"
	"rock/internal/controlplane/projectci"
)

type planReader interface {
	BuildPlans(context.Context, project.Project, uuid.UUID) ([]persistence.BuildPlan, error)
	PlanByOperation(context.Context, project.Project, uuid.UUID) (persistence.BuildPlan, error)
}

func (h handlers) preflightBatch(c *gin.Context) {
	p, ok := h.ciProject(c)
	if !ok {
		return
	}
	store, ok := h.projectCIAccess.(*persistence.ProjectCIStore)
	if !ok || !snapshotsEnabled(p.ID) {
		ciError(c, projectci.ErrNotConfigured)
		return
	}
	var req struct {
		SnapshotID uuid.UUID             `json:"snapshot_id"`
		Plans      []projectci.BatchPlan `json:"plans"`
	}
	if decodeCommand(c, &req) != nil {
		writeError(c, 422, "INVALID_BATCH", "请选择快照和构建方案。")
		return
	}
	result, err := store.PreflightBatch(c.Request.Context(), p, sessionFrom(c).User.ID, req.SnapshotID, req.Plans)
	if errors.Is(err, projectci.ErrInvalid) {
		writeError(c, 422, "INVALID_BATCH", "请选择一个快照和 1 至 4 个不同的构建方案。")
		return
	}
	if err != nil {
		writeError(c, 503, "BATCH_UNAVAILABLE", "预检失败，请检查快照和存储状态。")
		return
	}
	writeSuccess(c, 200, result)
}

func (h handlers) submitBatch(c *gin.Context) {
	p, ok := h.ciProject(c)
	if !ok {
		return
	}
	store, ok := h.projectCIAccess.(*persistence.ProjectCIStore)
	commands, ready := h.projectCICommands.(interface {
		RunBuildBatch(context.Context, command.Actor, projectci.BuildBatch) (operation.Operation, error)
	})
	if !ok || !ready || !snapshotsEnabled(p.ID) {
		ciError(c, projectci.ErrNotConfigured)
		return
	}
	actor := command.Actor{UserID: sessionFrom(c).User.ID, Scope: scopeFrom(c)}
	var req persistence.BatchPreview
	if decodeCommand(c, &req) != nil || idempotencyKeyFrom(c) != req.Batch.ID.String() || !store.VerifyBatch(p, actor.UserID, req) {
		writeError(c, 409, "INVALID_PREVIEW", "确认信息无效，请重新预检。")
		return
	}
	op, err := commands.RunBuildBatch(c.Request.Context(), actor, req.Batch)
	if errors.Is(err, projectci.ErrConflict) || errors.Is(err, projectci.ErrCredential) || errors.Is(err, projectci.ErrInvalid) || errors.Is(err, projectci.ErrPlanChanged) {
		writeError(c, 409, "BATCH_CHANGED", "预检已过期，或方案、快照及仓库授权发生变化，请重新预检。")
		return
	}
	if ciError(c, err) {
		return
	}
	if op.Status != operation.StatusSucceeded {
		ciError(c, projectci.ErrConflict)
		return
	}
	ids := make([]uuid.UUID, 0, len(req.Batch.Items))
	for _, item := range req.Batch.Items {
		ids = append(ids, item.RunID)
	}
	writeSuccess(c, 202, gin.H{"batch_id": req.Batch.ID, "run_ids": ids})
}

func (h handlers) buildPlans(c *gin.Context) {
	p, ok := h.ciProject(c)
	if !ok {
		return
	}
	store, ok := h.projectCIQueries.(planReader)
	if !ok {
		ciError(c, projectci.ErrNotConfigured)
		return
	}
	var id uuid.UUID
	if param := c.Param("plan_id"); param != "" {
		var err error
		id, err = commandPathID(param)
		if err != nil || id == uuid.Nil {
			writeError(c, 400, "INVALID_COMMAND", "构建方案地址无效。")
			return
		}
	}
	items, err := store.BuildPlans(c.Request.Context(), p, id)
	if ciError(c, err) {
		return
	}
	response := gin.H{"items": items}
	if id == uuid.Nil && snapshotsEnabled(p.ID) && projectci.PipelineDigest() != "" {
		response["pipeline_templates"] = projectci.PipelineTemplates()
	}
	writeSuccess(c, 200, response)
}

func (h handlers) saveBuildPlan(c *gin.Context) {
	p, ok := h.ciProject(c)
	if !ok {
		return
	}
	store, ok := h.projectCIQueries.(planReader)
	commands, ready := h.projectCICommands.(interface {
		SaveBuildPlan(context.Context, command.Actor, string, command.SaveBuildPlan) (operation.Operation, error)
	})
	if !ok || !ready || !projectci.BuildEnabled(p.ID) {
		ciError(c, projectci.ErrNotConfigured)
		return
	}
	var body struct {
		projectci.PlanFields
		ExpectedVersion int `json:"expected_version"`
	}
	if decodeCommand(c, &body) != nil || !body.Valid() {
		writeError(c, 422, "INVALID_BUILD_PLAN", "请检查方案名称、相对目录、镜像名称和仓库授权。")
		return
	}
	req := command.SaveBuildPlan{TeamID: p.TeamID, ProjectID: p.ID, PlanFields: body.PlanFields, ExpectedVersion: body.ExpectedVersion}
	status := 201
	if param := c.Param("plan_id"); param != "" {
		var err error
		req.PlanID, err = commandPathID(param)
		if err != nil || req.PlanID == uuid.Nil || body.ExpectedVersion < 1 {
			writeError(c, 400, "INVALID_COMMAND", "构建方案地址或版本无效。")
			return
		}
		status = 200
	} else if body.ExpectedVersion != 0 {
		writeError(c, 400, "INVALID_COMMAND", "新建方案无需指定版本。")
		return
	}
	ctx := c.Request.Context()
	op, err := commands.SaveBuildPlan(ctx, command.Actor{UserID: sessionFrom(c).User.ID, Scope: scopeFrom(c)}, idempotencyKeyFrom(c), req)
	if errors.Is(err, projectci.ErrCredential) || errors.Is(err, projectci.ErrInvalid) {
		writeError(c, 422, "INVALID_BUILD_TARGET", "镜像路径无效或仓库授权已失效。")
		return
	}
	if ciError(c, err) {
		return
	}
	if op.Status != operation.StatusSucceeded {
		ciError(c, projectci.ErrPlanChanged)
		return
	}
	item, err := store.PlanByOperation(ctx, p, op.ID)
	if ciError(c, err) {
		return
	}
	writeSuccess(c, status, item)
}
