package httpapi

import (
	"errors"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"rock/internal/controlplane/persistence"
)

func registryResponse(c *gin.Context, status int, data any, err error) {
	switch {
	case err == nil:
		writeSuccess(c, status, data)
	case errors.Is(err, persistence.ErrOCIInvalid):
		writeError(c, 422, "INVALID_OCI", "请检查仓库地址、账号密码、命名空间和镜像引用。HTTP 仅支持匿名访问。")
	case errors.Is(err, persistence.ErrOCIDenied):
		writeError(c, 403, "OCI_DENIED", "请核对团队角色及源镜像和目标镜像所在命名空间的授权。")
	case errors.Is(err, persistence.ErrOCIConflict):
		writeError(c, 409, "OCI_CONFLICT", "配置或任务状态冲突，请刷新核对。删除仓库前请先撤销所有授权。")
	case errors.Is(err, gorm.ErrRecordNotFound):
		writeError(c, 404, "OCI_NOT_FOUND", "未找到仓库、授权、团队或复制任务。")
	case errors.Is(err, persistence.ErrOCIRead):
		writeError(c, 502, "OCI_READ_FAILED", "无法读取仓库目录或标签，请检查证书、访问权限及仓库是否支持目录查询。")
	default:
		writeError(c, 503, "OCI_UNAVAILABLE", "平台制品仓库服务暂不可用。")
	}
}

func registryBody[T any](fn func(*gin.Context, T)) gin.HandlerFunc {
	return func(c *gin.Context) {
		var body T
		if decodeCommand(c, &body) != nil {
			registryResponse(c, 0, nil, persistence.ErrOCIInvalid)
			return
		}
		fn(c, body)
	}
}

func registerPlatformRegistries(admin, teams *gin.RouterGroup, h handlers) {
	s, _ := h.projectCIAccess.(*persistence.ProjectCIStore)
	ready := func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		if s == nil {
			writeError(c, 503, "OCI_UNAVAILABLE", "平台制品仓库服务未配置。")
			c.Abort()
		}
	}
	p := admin.Group("/platform-registries", ready)
	t := teams.Group("/platform-registries", ready)
	for _, group := range []*gin.RouterGroup{p, t} {
		teamID := func(c *gin.Context) string {
			if group == p {
				return ""
			}
			return scopeFrom(c).ActiveTeamID.String()
		}
		group.GET("", func(c *gin.Context) {
			out, err := s.PlatformRegistryDirectory(c.Request.Context(), teamID(c))
			registryResponse(c, 200, out, err)
		})
		group.GET("/:key/snapshot", func(c *gin.Context) {
			out, err := s.PlatformRegistrySnapshot(c.Request.Context(), teamID(c), c.Param("key"))
			registryResponse(c, 200, out, err)
		})
		group.GET("/:key/content", func(c *gin.Context) {
			items, err := s.PlatformRegistryContents(c.Request.Context(), teamID(c), c.Param("key"), c.Query("namespace"), c.Query("repository"))
			registryResponse(c, 200, gin.H{"items": items}, err)
		})
	}
	changes := p.Group("", idempotencyKeyMiddleware(), platformCommandScopeMiddleware())
	changes.POST("", registryBody(func(c *gin.Context, in persistence.RegistryInput) {
		data, err := s.SavePlatformRegistry(c.Request.Context(), "", in)
		registryResponse(c, 201, data, err)
	}))
	changes.PUT("/:key", registryBody(func(c *gin.Context, in persistence.RegistryInput) {
		if in.Version < 1 {
			registryResponse(c, 0, nil, persistence.ErrOCIInvalid)
			return
		}
		data, err := s.SavePlatformRegistry(c.Request.Context(), c.Param("key"), in)
		registryResponse(c, 200, data, err)
	}))
	changes.DELETE("/:key", registryBody(func(c *gin.Context, in struct {
		Version int `json:"expected_version"`
	}) {
		registryResponse(c, 200, gin.H{}, s.DeletePlatformRegistry(c.Request.Context(), c.Param("key"), in.Version))
	}))
	changes.POST("/:key/sync", func(c *gin.Context) {
		err := s.RequestRegistrySync(c.Request.Context(), c.Param("key"))
		registryResponse(c, 202, gin.H{"syncing": true}, err)
	})
	changes.POST("/:key/check", func(c *gin.Context) {
		data, err := s.CheckPlatformRegistry(c.Request.Context(), c.Param("key"))
		registryResponse(c, 200, data, err)
	})
	changes.POST("/:key/grants", registryBody(func(c *gin.Context, in struct {
		persistence.RegistryGrantInput
		Namespaces []string `json:"namespaces"`
	}) {
		if in.Namespaces != nil {
			if in.Namespace != "" {
				registryResponse(c, 0, nil, persistence.ErrOCIInvalid)
				return
			}
			data, err := s.UpdatePlatformRegistryGrants(c.Request.Context(), c.Param("key"), persistence.RegistryGrantChanges{
				TeamID: in.TeamID, Namespaces: in.Namespaces,
			})
			registryResponse(c, 201, data, err)
			return
		}
		data, err := s.GrantPlatformRegistry(c.Request.Context(), c.Param("key"), in.RegistryGrantInput)
		registryResponse(c, 201, data, err)
	}))
	changes.PATCH("/:key/grants", registryBody(func(c *gin.Context, in persistence.RegistryGrantChanges) {
		data, err := s.UpdatePlatformRegistryGrants(c.Request.Context(), c.Param("key"), in)
		if errors.Is(err, persistence.ErrOCIConflict) {
			writeError(c, 409, "OCI_CONFLICT", "授权已变化，请刷新仓库列表后重新确认。")
			return
		}
		registryResponse(c, 200, data, err)
	}))
	changes.DELETE("/:key/grants/:grant_id", func(c *gin.Context) {
		registryResponse(c, 200, gin.H{}, s.RevokePlatformRegistry(c.Request.Context(), c.Param("key"), c.Param("grant_id")))
	})
	t.GET("/copies/:id", func(c *gin.Context) {
		data, err := s.PlatformCopy(c.Request.Context(), scopeFrom(c).ActiveTeamID.String(), c.Param("id"))
		registryResponse(c, 200, data, err)
	})
	copies := t.Group("/copies", requireDevelopment, idempotencyKeyMiddleware())
	enqueue := func(c *gin.Context, in persistence.CopyInput) {
		scope := scopeFrom(c)
		data, err := s.QueuePlatformCopy(c.Request.Context(), scope.ActiveTeamID.String(), scope.ActorUserID.String(), idempotencyKeyFrom(c), c.Param("id"), in)
		registryResponse(c, 202, data, err)
	}
	copies.POST("", registryBody(enqueue))
	copies.POST("/:id/retry", func(c *gin.Context) { enqueue(c, persistence.CopyInput{}) })
	copies.POST("/:id/cancel", func(c *gin.Context) {
		data, err := s.CancelPlatformCopy(c.Request.Context(), scopeFrom(c).ActiveTeamID.String(), c.Param("id"))
		registryResponse(c, 200, data, err)
	})
}
