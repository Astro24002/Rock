package httpapi

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/team"
)

type lifecycleClock struct{ at time.Time }

func (c lifecycleClock) Now() time.Time { return c.at }

func TestTeamLifecycleHTTP(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { pool.Close() })
	require.NoError(t, persistence.AutoMigrateForTest(db))
	now, actor, id := time.Now().UTC(), uuid.New(), uuid.New()
	repo := persistence.NewRepository(db)
	require.NoError(t, repo.CreateTeam(t.Context(), team.Team{ID: id, Slug: "test", Name: "Test", Status: team.TeamStatusActive, ConfigVersion: 1, CreatedAt: now, UpdatedAt: now}))
	require.NoError(t, db.Exec(`INSERT INTO users (id,email,display_name,resource_username,status,profile_version,created_at,updated_at) VALUES (?,'admin@example.invalid','Admin','admin','active',1,?,?)`, actor, now, now).Error)
	h := handlers{clock: lifecycleClock{now}, platformRoles: repo, accountDirectory: repo}
	router := gin.New()
	router.Use(requestIDMiddleware(), func(c *gin.Context) { c.Set(contextSession, session{User: identity.User{ID: actor}}) })
	admin := router.Group("/v1/admin", h.requirePlatformAdmin)
	registerTeamLifecycle(admin, h)
	call := func(method, suffix, body, key string, code int) string {
		t.Helper()
		req := httptest.NewRequest(method, "/v1/admin/teams/"+id.String()+suffix, strings.NewReader(body))
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		req.Header.Set("X-Active-Team-Id", uuid.NewString())
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		require.Equal(t, code, res.Code, res.Body.String())
		if code == 200 {
			require.Equal(t, "no-store", res.Header().Get("Cache-Control"))
		}
		return res.Body.String()
	}
	call("PATCH", "", `{"expected_version":1,"name":"A"}`, "denied", 403)
	require.NoError(t, db.Exec(`INSERT INTO platform_role_bindings (id,user_id,role,scope,effective_at,grant_reference,status,version,created_at,updated_at) VALUES (?,?,'platform_admin','platform',?,'test','active',1,?,?)`, uuid.New(), actor, now.Add(-time.Hour), now, now).Error)
	call("PATCH", "", `{"name":"A"}`, "", 400)
	call("PATCH", "", `{"expected_version":1,"slug":"renamed"}`, "slug", 422)
	call("PATCH", "", `{"expected_version":1,"status":"deleted"}`, "status", 422)
	call("PATCH", "", `{"expected_version":1,"name":"A","note":"internal"}`, "edit", 200)
	call("PATCH", "", `{"expected_version":1,"name":"B"}`, "stale", 409)
	call("DELETE", "", `{"expected_version":2,"confirm_name":"Test"}`, "wrong", 409)
	value := credential.DeliveryEnvironment{ID: uuid.NewString(), TeamID: id.String(), Name: "secret-name"}
	require.NoError(t, db.Create(&value).Error)
	for _, response := range []string{call("GET", "/resources", "", "", 200), call("DELETE", "", `{"expected_version":2}`, "delete", 409)} {
		require.Contains(t, response, `"team_delivery_environments":1`)
		require.NotContains(t, response, "secret-name")
		require.NotContains(t, response, value.ID)
	}
	require.NoError(t, db.Model(&value).Update("deleted_at", now).Error)
	call("DELETE", "", `{"expected_version":2,"confirm_name":"A"}`, "confirmed", 200)
	call("GET", "/resources", "", "", 404)
}
