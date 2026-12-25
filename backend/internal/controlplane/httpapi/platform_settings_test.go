package httpapi

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/persistence"
)

type settingsClock struct{ now time.Time }

func (clock *settingsClock) Now() time.Time { return clock.now }

func TestPlatformSettingsHTTP(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { pool.Close() })
	require.NoError(t, persistence.AutoMigrateForTest(db))
	now, actor := time.Now().UTC(), uuid.New()
	repo := persistence.NewRepository(db)
	require.NoError(t, db.Exec(`INSERT INTO users (id,email,display_name,resource_username,status,profile_version,created_at,updated_at) VALUES (?,'settings@example.invalid','Settings','settings','active',1,?,?)`, actor, now, now).Error)
	require.NoError(t, db.Exec(`INSERT INTO platform_role_bindings (id,user_id,role,scope,effective_at,grant_reference,status,version,created_at,updated_at) VALUES (?,?,'platform_admin','platform',?,'test','active',1,?,?)`, uuid.New(), actor, now.Add(-time.Hour), now, now).Error)
	clock := &settingsClock{now}
	h := handlers{accountDirectory: repo, platformRoles: repo, clock: clock}
	router := gin.New()
	router.Use(requestIDMiddleware())
	var user uuid.UUID
	auth := router.Group("/v1", func(c *gin.Context) {
		if user == uuid.Nil {
			c.AbortWithStatus(401)
			return
		}
		c.Set(contextSession, session{User: identity.User{ID: user}})
	})
	registerPlatformSettings(router, auth.Group("/admin", h.requirePlatformAdmin), h)
	auth.GET("/me/announcement", h.platformAnnouncement)
	call := func(path, body, key string, code int) string {
		t.Helper()
		method := "GET"
		if body != "" {
			method = "PUT"
		}
		req := httptest.NewRequest(method, "/v1/"+path, strings.NewReader(body))
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		require.Equal(t, code, res.Code, res.Body.String())
		if code == 200 {
			require.Equal(t, "no-store", res.Header().Get("Cache-Control"))
		}
		return res.Body.String()
	}
	const general = "admin/settings/general"
	const security = "admin/settings/security"
	const retention = "admin/settings/retention"
	const notice = "me/announcement"
	call(notice, "", "", 401)
	call(general, "", "", 401)
	user = uuid.New()
	call(security, "", "", 403)
	call(retention, `{}`, "a", 403)
	user = actor
	require.Contains(t, call(general, "", "", 200), `"name":"Rock"`)
	require.Contains(t, call(security, "", "", 200), `"min_password_length":8`)
	require.Contains(t, call(retention, "", "", 200), `"login_days":90`)
	call(retention, `{}`, "", 400)
	call(security, `{"expected_version":1,"secret":"sentinel"}`, "b", 422)
	call(security, `{"expected_version":1,"session_hours":12,"min_password_length":12,"max_failed_attempts":3,"lockout_minutes":20}`, "c", 200)
	call(retention, `{"expected_version":1,"login_days":15,"audit_days":150}`, "c", 200)
	call(retention, `{"expected_version":1,"login_days":15,"audit_days":150}`, "d", 409)
	start, end := now.Add(time.Hour), now.Add(2*time.Hour)
	g, _, err := repo.GeneralSettings(t.Context())
	require.NoError(t, err)
	g.Name = "Test"
	g.Announcement = persistence.Announcement{Text: "private-sentinel", Level: "warning", Enabled: true, StartsAt: &start, EndsAt: &end, Dismissible: true}
	image := "UklGRiIAAABXRUJQVlA4IBYAAAAwAQCdASoBAAEADsD+JaQAA3AAAAAA"
	raw, err := json.Marshal(struct {
		Expected int `json:"expected_version"`
		persistence.GeneralUpdate
	}{1, persistence.GeneralUpdate{GeneralPolicy: g.GeneralPolicy, LogoPNG: &image, FaviconPNG: &image}})
	require.NoError(t, err)
	call(general, string(raw), "c", 200)
	user = uuid.Nil
	var public struct {
		Data map[string]string `json:"data"`
	}
	require.NoError(t, json.Unmarshal([]byte(call("branding", "", "", 200)), &public))
	require.Equal(t, map[string]string{"name": "Test", "logo_url": "/v1/branding/logo?v=2", "favicon_url": "/v1/branding/favicon?v=2"}, public.Data)
	require.True(t, strings.HasPrefix(call("branding/logo?v=2", "", "", 200), "\x89PNG"))
	user = uuid.New()
	require.NotContains(t, call(notice, "", "", 200), "private-sentinel")
	clock.now = start
	require.Contains(t, call(notice, "", "", 200), "private-sentinel")
	clock.now = end
	require.NotContains(t, call(notice, "", "", 200), "private-sentinel")
}
