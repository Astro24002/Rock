package httpapi

import (
	"errors"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/resources"
)

func registerNamespaceAccess(admin *gin.RouterGroup, h handlers, reader ResourceReader) {
	repo, _ := h.accountDirectory.(*persistence.Repository)
	api, _ := reader.(persistence.NamespaceDiscovery)
	group := admin.Group("", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		if repo == nil {
			writeError(c, 503, "NAMESPACE_UNAVAILABLE", "暂时无法查询命名空间授权。")
			c.Abort()
		}
	})
	group.GET("/namespaces", func(c *gin.Context) {
		data, err := repo.NamespaceInventory(c.Request.Context(), sessionFrom(c).User.ID, api, c.Query("name"))
		namespaceResponse(c, data, err)
	})
	changes := group.Group("/namespace-grants", idempotencyKeyMiddleware(), platformCommandScopeMiddleware())
	changes.PUT("/:namespace", environmentBody(func(c *gin.Context, a persistence.EnvironmentActor, _ uuid.UUID, in struct {
		UID    uuid.UUID `json:"uid"`
		TeamID uuid.UUID `json:"team_id"`
	}) {
		data, err := repo.GrantExternalNamespace(c.Request.Context(), a, api, c.Param("namespace"), in.UID, in.TeamID)
		namespaceResponse(c, data, err)
	}))
	changes.DELETE("/:namespace", environmentBody(func(c *gin.Context, a persistence.EnvironmentActor, _ uuid.UUID, in struct {
		Revision uuid.UUID `json:"revision"`
	}) {
		data, err := repo.RevokeExternalNamespace(c.Request.Context(), a, c.Param("namespace"), in.Revision)
		namespaceResponse(c, data, err)
	}))
}

func namespaceResponse(c *gin.Context, data any, err error) {
	switch {
	case errors.Is(err, persistence.ErrEnvironmentConflict), errors.Is(err, resources.ErrChanged):
		writeError(c, 409, "NAMESPACE_CONFLICT", "命名空间已被占用、受到保护或授权已变更，请刷新后核实。")
	case errors.Is(err, resources.ErrRBAC):
		writeError(c, 403, "NAMESPACE_DISCOVERY_DENIED", "Rock 服务账号无权核实此命名空间。")
	case errors.Is(err, persistence.ErrEnvironmentInput):
		writeError(c, 422, "INVALID_COMMAND", "请检查命名空间、团队和授权版本。")
	default:
		environmentResponse(c, 200, data, err)
	}
}
