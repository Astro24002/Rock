package httpapi

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"rock/internal/controlplane/namespaceops"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/team"
)

func registerEnvironmentLifecycle(admin, teamScoped *gin.RouterGroup, h handlers) {
	r, _ := h.accountDirectory.(*persistence.Repository)
	registerEnvironmentRoutes(admin, teamScoped, persistence.NewEnvironmentLifecycle(r))
}

func registerEnvironmentRoutes(admin, teamScoped *gin.RouterGroup, s *persistence.EnvironmentLifecycle) {
	ready := func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		if s.Repository == nil {
			environmentResponse(c, 0, nil, namespaceops.ErrUnavailable)
			c.Abort()
			return
		}
		c.Next()
	}
	p := admin.Group("", ready)
	t := teamScoped.Group("", ready)
	list := func(c *gin.Context) {
		var tid uuid.UUID
		if c.Param("team_id") != "" {
			tid = *scopeFrom(c).ActiveTeamID
		}
		types, err := s.EnvironmentTypes(c.Request.Context(), sessionFrom(c).User.ID, tid)
		environmentResponse(c, 200, gin.H{"types": types}, err)
	}
	p.GET("/environment-types", list)
	t.GET("/environment-types", list)
	p.GET("/reclaims", func(c *gin.Context) {
		var tid uuid.UUID
		if raw := c.Query("team_id"); raw != "" {
			var err error
			tid, err = commandPathID(raw)
			if err != nil {
				environmentResponse(c, 0, nil, persistence.ErrEnvironmentInput)
				return
			}
		}
		rows, err := s.Reclaims(c.Request.Context(), sessionFrom(c).User.ID, tid, c.Query("status"))
		environmentResponse(c, 200, gin.H{"reclaims": rows}, err)
	})
	platform := p.Group("", idempotencyKeyMiddleware(), platformCommandScopeMiddleware())
	business := t.Group("", requireTeamAdmin, idempotencyKeyMiddleware())
	platform.POST("/environment-types", environmentBody(func(c *gin.Context, a persistence.EnvironmentActor, _ uuid.UUID, in struct {
		persistence.EnvironmentTypeInput
		Slug string `json:"slug"`
	}) {
		result, err := s.SaveEnvironmentType(c.Request.Context(), a, uuid.Nil, in.Slug, 0, in.EnvironmentTypeInput)
		environmentResponse(c, 201, result, err)
	}))
	platform.PATCH("/environment-types/:id", environmentBody(func(c *gin.Context, a persistence.EnvironmentActor, id uuid.UUID, in struct {
		persistence.EnvironmentTypeInput
		ExpectedVersion int `json:"expected_version"`
	}) {
		result, err := s.SaveEnvironmentType(c.Request.Context(), a, id, "", in.ExpectedVersion, in.EnvironmentTypeInput)
		environmentResponse(c, 200, result, err)
	}))
	platform.DELETE("/environment-types/:id", environmentBody(func(c *gin.Context, a persistence.EnvironmentActor, id uuid.UUID, in struct {
		ExpectedVersion int `json:"expected_version"`
	}) {
		result, err := s.DeleteEnvironmentType(c.Request.Context(), a, id, in.ExpectedVersion)
		environmentResponse(c, 200, result, err)
	}))
	platform.PUT("/teams/:team_id/environment-types", environmentBody(func(c *gin.Context, a persistence.EnvironmentActor, _ uuid.UUID, in struct {
		TypeIDs []uuid.UUID `json:"type_ids"`
	}) {
		tid, err := commandPathID(c.Param("team_id"))
		if err != nil {
			environmentResponse(c, 0, nil, persistence.ErrEnvironmentInput)
			return
		}
		result, err := s.SetTeamEnvironmentTypes(c.Request.Context(), a, tid, in.TypeIDs)
		environmentResponse(c, 200, result, err)
	}))
	business.POST("/delivery/environments", environmentBody(func(c *gin.Context, a persistence.EnvironmentActor, _ uuid.UUID, in struct {
		TypeID uuid.UUID `json:"type_id"`
		Note   string    `json:"note"`
	}) {
		result, err := s.Create(c.Request.Context(), a, *scopeFrom(c).ActiveTeamID, in.TypeID, in.Note)
		status := 201
		if result.Status != "active" {
			status = 202
		}
		environmentResponse(c, status, result, err)
	}))
	business.DELETE("/delivery/environments/:id", environmentBody(func(c *gin.Context, a persistence.EnvironmentActor, id uuid.UUID, in struct {
		ExpectedVersion int    `json:"expected_version"`
		ConfirmName     string `json:"confirm_name"`
	}) {
		result, err := s.Retire(c.Request.Context(), a, *scopeFrom(c).ActiveTeamID, id, in.ExpectedVersion, in.ConfirmName)
		environmentResponse(c, 200, result, err)
	}))
	platform.POST("/reclaims/:id/preflight", environmentBody(func(c *gin.Context, a persistence.EnvironmentActor, id uuid.UUID, _ struct{}) {
		result, err := s.Preflight(c.Request.Context(), a, id)
		environmentResponse(c, 200, result, err)
	}))
	platform.POST("/reclaims/:id/confirm", environmentBody(func(c *gin.Context, a persistence.EnvironmentActor, id uuid.UUID, in struct {
		PlanID      uuid.UUID `json:"plan_id"`
		ConfirmName string    `json:"confirm_name"`
	}) {
		result, err := s.Confirm(c.Request.Context(), a, id, in.PlanID, in.ConfirmName)
		environmentResponse(c, 202, result, err)
	}))
}

func environmentBody[T any](handle func(*gin.Context, persistence.EnvironmentActor, uuid.UUID, T)) gin.HandlerFunc {
	return func(c *gin.Context) {
		var id uuid.UUID
		var err error
		if raw := c.Param("id"); raw != "" {
			id, err = commandPathID(raw)
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
		var input *T
		if err != nil || decodeCommand(c, &input) != nil || input == nil {
			environmentResponse(c, 0, nil, persistence.ErrEnvironmentInput)
			return
		}
		a := persistence.EnvironmentActor{ID: sessionFrom(c).User.ID, Key: idempotencyKeyFrom(c), RequestID: requestIDFrom(c)}
		handle(c, a, id, *input)
	}
}

func environmentResponse(c *gin.Context, status int, data any, err error) {
	switch {
	case err == nil:
		writeSuccess(c, status, data)
	case errors.Is(err, team.ErrAccessDenied), errors.Is(err, team.ErrPlatformRoleRequired):
		writeError(c, 403, "ENVIRONMENT_DENIED", "无权执行此操作。")
	case errors.Is(err, gorm.ErrRecordNotFound):
		writeError(c, 404, "ENVIRONMENT_NOT_FOUND", "记录不存在或不在可见范围内。")
	case errors.Is(err, persistence.ErrEnvironmentInput), errors.Is(err, namespaceops.ErrReserved):
		writeError(c, 422, "INVALID_COMMAND", "请检查环境类型、授权范围、名称和版本。")
	case errors.Is(err, namespaceops.ErrExists):
		writeError(c, 409, "NAMESPACE_EXISTS", "环境创建异常：命名空间已存在，请联系平台管理员")
	case errors.Is(err, persistence.ErrEnvironmentConflict), errors.Is(err, namespaceops.ErrChanged), errors.Is(err, namespaceops.ErrAbsent):
		writeError(c, 409, "ENVIRONMENT_CONFLICT", "名称重复、存在关联、版本已变更或确认已失效，请刷新后重新核实。")
	default:
		writeError(c, 503, "ENVIRONMENT_UNAVAILABLE", "无法核实环境或集群状态，请联系平台管理员。")
	}
}
