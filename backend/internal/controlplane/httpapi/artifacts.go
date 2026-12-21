package httpapi

import (
	"errors"
	"regexp"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"rock/internal/controlplane/artifact"
	"rock/internal/controlplane/command"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/projectci"
)

var artifactDigestQuery = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

func (h handlers) projectOrigins(c *gin.Context) {
	p, ok := h.ciProject(c)
	if !ok {
		return
	}
	q := artifact.Query{TeamID: p.TeamID, ProjectID: p.ID, Limit: 20}
	if run := c.Query("run_id"); run != "" {
		var err error
		q.RunID, err = commandPathID(run)
		if err != nil {
			writeError(c, 400, "INVALID_RUN", "集成记录地址无效")
			return
		}
	}
	if cursor := c.Query("cursor"); cursor != "" {
		var err error
		q.Cursor, err = commandPathID(cursor)
		if err != nil {
			writeError(c, 400, "INVALID_CURSOR", "分页位置无效")
			return
		}
	}
	page, err := h.projectCIQueries.ProjectOrigins(c.Request.Context(), q)
	if errors.Is(err, projectci.ErrInvalid) {
		writeError(c, 400, "INVALID_CURSOR", "分页位置无效")
		return
	}
	if !ciError(c, err) {
		writeSuccess(c, 200, gin.H{"origins": page.Origins, "next_cursor": page.Next})
	}
}

func (h handlers) getVerification(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if h.projectCIQueries == nil {
		writeError(c, 503, "UNAVAILABLE", "验证服务不可用")
		return
	}
	id, err := commandPathID(c.Param("verification_id"))
	if err != nil {
		writeError(c, 400, "INVALID_ID", "验证记录地址无效")
		return
	}
	v, err := h.projectCIQueries.FindVerification(c.Request.Context(), *scopeFrom(c).ActiveTeamID, id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		writeError(c, 404, "VERIFICATION_NOT_FOUND", "未找到验证记录")
		return
	}
	if !ciError(c, err) {
		writeSuccess(c, 200, v)
	}
}

func (h handlers) verifyArtifact(c *gin.Context) {
	if h.projectCICommands == nil {
		writeError(c, 503, "UNAVAILABLE", "验证服务不可用")
		return
	}
	id, err := commandPathID(c.Param("origin_id"))
	var body struct {
		Version int `json:"policy_version"`
	}
	if err != nil || decodeCommand(c, &body) != nil || body.Version < 1 {
		writeError(c, 400, "INVALID_COMMAND", "制品来源或验证策略无效")
		return
	}
	scope := scopeFrom(c)
	op, err := h.projectCICommands.VerifyArtifact(c.Request.Context(), command.Actor{UserID: scope.ActorUserID, Scope: scope}, idempotencyKeyFrom(c), command.VerifyArtifact{TeamID: *scope.ActiveTeamID, OriginID: id, PolicyVersion: body.Version})
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		writeError(c, 404, "ORIGIN_NOT_FOUND", "未找到制品来源")
	case errors.Is(err, projectci.ErrConflict), errors.Is(err, persistence.ErrOperationIdempotencyConflict):
		writeError(c, 409, "VERIFICATION_CONFLICT", "制品、授权或验证策略已变化，请刷新后重试")
	case errors.Is(err, projectci.ErrNotConfigured):
		writeError(c, 409, "ARGO_NOT_CONFIGURED", "平台尚未启用 Argo")
	case err != nil:
		credentialCommandError(c, err)
	case op.Status == operation.StatusFailed:
		writeError(c, 409, "VERIFICATION_CONFLICT", "验证请求未受理")
	default:
		writeSuccess(c, 202, gin.H{"operation_id": op.ID, "verification_id": op.ID})
	}
}

func (h handlers) artifacts(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if h.projectCIQueries == nil {
		writeError(c, 503, "UNAVAILABLE", "制品服务不可用")
		return
	}
	q := artifact.Query{TeamID: *scopeFrom(c).ActiveTeamID, RegistryKey: c.Query("registry_key"), Digest: c.Query("digest")}
	limit, err := strconv.Atoi(c.DefaultQuery("limit", "20"))
	if err != nil || limit < 1 || limit > 100 || len(q.RegistryKey) > 63 || q.Digest != "" && !artifactDigestQuery.MatchString(q.Digest) {
		writeError(c, 400, "INVALID_FILTER", "制品筛选条件无效")
		return
	}
	q.Limit = limit
	for key, dest := range map[string]*uuid.UUID{"project_id": &q.ProjectID, "run_id": &q.RunID, "cursor": &q.Cursor, "artifact_id": &q.ArtifactID} {
		value := c.Query(key)
		if key == "artifact_id" {
			value = c.Param(key)
		}
		if value == "" {
			continue
		}
		*dest, err = uuid.Parse(value)
		if err != nil || *dest == uuid.Nil {
			writeError(c, 400, "INVALID_FILTER", "制品筛选条件无效")
			return
		}
	}
	var response any
	if q.ArtifactID == uuid.Nil {
		response, err = h.projectCIQueries.ListArtifacts(c.Request.Context(), q)
	} else {
		response, err = h.projectCIQueries.ArtifactDetail(c.Request.Context(), q)
	}
	switch {
	case errors.Is(err, projectci.ErrNotFound):
		writeError(c, 404, "ARTIFACT_NOT_FOUND", "未找到制品")
	case errors.Is(err, projectci.ErrInvalid):
		writeError(c, 400, "INVALID_CURSOR", "分页位置无效")
	case err != nil:
		writeError(c, 500, "INTERNAL_ERROR", "读取制品失败")
	default:
		writeSuccess(c, 200, response)
	}
}
