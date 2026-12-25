package httpapi

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/project"
	"rock/internal/controlplane/team"
)

func registerPlatformSettings(router *gin.Engine, admin *gin.RouterGroup, h handlers) {
	repo, _ := h.accountDirectory.(*persistence.Repository)
	router.GET("/v1/branding", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		if repo == nil {
			settingsUnavailable(c)
			return
		}
		data, version, err := repo.GeneralSettings(c.Request.Context())
		if err != nil {
			settingsUnavailable(c)
			return
		}
		// Public by design. Do not embed the authenticated settings document.
		public := gin.H{"name": data.Name}
		suffix := "?v=" + strconv.FormatUint(version, 10)
		if data.Logo {
			public["logo_url"] = "/v1/branding/logo" + suffix
		}
		if data.Favicon {
			public["favicon_url"] = "/v1/branding/favicon" + suffix
		}
		writeSuccess(c, 200, public)
	})
	for _, kind := range []string{"logo", "favicon"} {
		router.GET("/v1/branding/"+kind, func(c *gin.Context) {
			c.Header("Cache-Control", "no-store")
			c.Header("X-Content-Type-Options", "nosniff")
			if repo == nil {
				settingsUnavailable(c)
				return
			}
			data, err := repo.BrandImage(c.Request.Context(), kind)
			if errors.Is(err, gorm.ErrRecordNotFound) {
				writeError(c, 404, "BRAND_NOT_FOUND", "未设置品牌图片")
				return
			}
			if err != nil {
				settingsUnavailable(c)
				return
			}
			c.Data(200, "image/png", data)
		})
	}
	for _, section := range []string{"general", "security", "retention"} {
		handler := func(c *gin.Context) {
			c.Header("Cache-Control", "no-store")
			if repo == nil {
				settingsUnavailable(c)
				return
			}
			if c.Request.Method == http.MethodGet {
				readPlatformSetting(c, repo, section)
				return
			}
			size := int64(4096)
			if section == "general" {
				size = 1 << 20
			}
			c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, size)
			result, err := putPlatformSetting(c, repo, section)
			switch {
			case err == nil:
				writeSuccess(c, 200, result)
			case errors.Is(err, persistence.ErrSettingConflict):
				writeError(c, 409, "SETTING_CONFLICT", "配置版本或请求冲突，请重新读取后再修改。")
			case errors.Is(err, persistence.ErrInvalidSetting):
				writeError(c, 422, "INVALID_SETTING", "请检查设置范围、公告时间及图片格式与大小。")
			case errors.Is(err, team.ErrPlatformRoleRequired):
				writeError(c, 403, "PLATFORM_ROLE_REQUIRED", "需要平台管理员权限。")
			default:
				settingsUnavailable(c)
			}
		}
		admin.GET("/settings/"+section, handler)
		admin.PUT("/settings/"+section, idempotencyKeyMiddleware(), handler)
	}
}

func settingsUnavailable(c *gin.Context) {
	writeError(c, 503, "SETTINGS_UNAVAILABLE", "暂时无法读取或保存系统配置。")
}

func (h handlers) platformAnnouncement(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	repo, _ := h.accountDirectory.(*persistence.Repository)
	if repo == nil {
		settingsUnavailable(c)
		return
	}
	g, _, err := repo.GeneralSettings(c.Request.Context())
	if err != nil {
		settingsUnavailable(c)
		return
	}
	now := h.clock.Now().UTC()
	data := gin.H{"timezone": g.Timezone, "server_time": now, "user_id": sessionFrom(c).User.ID}
	a := g.Announcement
	if a.Active(now) {
		data["announcement"] = a
		data["version"] = g.AnnouncementVersion
	} else if a.Enabled && a.StartsAt != nil && now.Before(*a.StartsAt) {
		data["next_start"] = a.StartsAt
	}
	writeSuccess(c, 200, data)
}

func readPlatformSetting(c *gin.Context, r *persistence.Repository, section string) {
	ctx := c.Request.Context()
	switch section {
	case "general":
		data, v, err := r.GeneralSettings(ctx)
		if err != nil {
			settingsUnavailable(c)
			return
		}
		writeSuccess(c, 200, struct {
			Version uint64 `json:"version"`
			persistence.GeneralSettings
		}{v, data})
	case "security":
		data, v, err := r.SecuritySettings(ctx)
		if err != nil {
			settingsUnavailable(c)
			return
		}
		writeSuccess(c, 200, struct {
			Version uint64 `json:"version"`
			persistence.SecuritySettings
		}{v, data})
	case "retention":
		data, v, err := r.VersionedRetention(ctx)
		if err != nil {
			settingsUnavailable(c)
			return
		}
		writeSuccess(c, 200, struct {
			Version uint64 `json:"version"`
			persistence.RetentionPolicy
		}{v, data})
	}
}

func putPlatformSetting(c *gin.Context, r *persistence.Repository, section string) (persistence.SettingReceipt, error) {
	ctx, actor, key := c.Request.Context(), sessionFrom(c).User.ID, idempotencyKeyFrom(c)
	switch section {
	case "general":
		// Zero is a valid quota, unlike an absent limit.
		var body struct {
			Expected     uint64                   `json:"expected_version"`
			Name         string                   `json:"name"`
			Language     string                   `json:"language"`
			Timezone     string                   `json:"timezone"`
			Announcement persistence.Announcement `json:"announcement"`
			Logo         *string                  `json:"logo_upload"`
			Favicon      *string                  `json:"favicon_upload"`
			Quota        struct {
				Total   *int `json:"total_limit"`
				Daily   *int `json:"daily_limit"`
				Monthly *int `json:"monthly_limit"`
			} `json:"project_defaults"`
		}
		if decodeCommand(c, &body) == nil && body.Quota.Total != nil && body.Quota.Daily != nil && body.Quota.Monthly != nil {
			q := project.Quota{Total: *body.Quota.Total, Daily: *body.Quota.Daily, Monthly: *body.Quota.Monthly}
			policy := persistence.GeneralPolicy{Name: body.Name, Timezone: body.Timezone, Language: body.Language, ProjectDefaults: q, Announcement: body.Announcement}
			return r.UpdateGeneral(ctx, actor, key, body.Expected, persistence.GeneralUpdate{GeneralPolicy: policy, LogoPNG: body.Logo, FaviconPNG: body.Favicon})
		}
	case "security":
		var body struct {
			Expected uint64 `json:"expected_version"`
			persistence.SecuritySettings
		}
		if decodeCommand(c, &body) == nil {
			return r.UpdateSecurity(ctx, actor, key, body.Expected, body.SecuritySettings)
		}
	case "retention":
		var body struct {
			Expected uint64 `json:"expected_version"`
			persistence.RetentionPolicy
		}
		if decodeCommand(c, &body) == nil {
			return r.UpdateRetention(ctx, actor, key, body.Expected, body.RetentionPolicy)
		}
	}
	return persistence.SettingReceipt{}, persistence.ErrInvalidSetting
}
