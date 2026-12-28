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
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/scope"
	"rock/internal/controlplane/team"
)

func TestEnvironmentLifecycleHTTP(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+uuid.NewString()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, persistence.AutoMigrateForTest(db))
	if !db.Migrator().HasTable(&persistence.EnvironmentType{}) {
		require.NoError(t, persistence.MigrateEnvironmentLifecycle(db))
	}
	uid, tid := uuid.New(), uuid.New()
	now := time.Now().UTC().Add(-time.Hour)
	require.NoError(t, db.Exec(`INSERT INTO teams(id,slug,name,status,config_version,created_at,updated_at) VALUES(?,?,?,?,?,?,?)`, tid, "demo", "Demo", "active", 1, now, now).Error)
	require.NoError(t, db.Exec(`INSERT INTO users(id,email,display_name,resource_username,status,profile_version,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?)`, uid, "user@example.org", "test", "test", "active", 1, now, now).Error)
	require.NoError(t, db.Exec(`INSERT INTO platform_role_bindings(id,user_id,role,scope,status,version,effective_at,grant_reference,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?)`, uuid.New(), uid, "platform_admin", "platform", "active", 1, now, "test", now, now).Error)
	r := gin.New()
	role := team.RoleAdmin
	r.Use(requestIDMiddleware(), func(c *gin.Context) {
		c.Set(contextSession, session{User: identity.User{ID: uid}})
		c.Set(contextScope, scope.RequestScope{ActorUserID: uid, ActiveTeamID: &tid, MembershipRole: &role})
		c.Next()
	})
	registerEnvironmentLifecycle(r.Group("/admin"), r.Group("/teams/:team_id"), handlers{accountDirectory: persistence.NewRepository(db)})
	call := func(method, path, payload, key string, status int) string {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(payload))
		if key != "" {
			req.Header.Set(headerIdempotencyKey, key)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, status, w.Code, w.Body.String())
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		require.NotContains(t, w.Body.String(), "sensitive-fixture")
		return w.Body.String()
	}
	const path = "/admin/environment-types"
	const payload = `{"slug":"review","name":"Review","note":"","scope":"teams","team_ids":[]}`
	call("POST", path, strings.Replace(payload, "teams", "global", 1), "global", 422)
	call("POST", path, payload, "", 400)
	require.Contains(t, call("POST", path, payload, "op", 201), `"operation_id"`)
	require.Contains(t, call("GET", path, "", "", 200), `"slug":"review"`)
	call("POST", path, strings.ReplaceAll(payload, "review", "demo"), "op", 409)
	call("PATCH", path+"/"+uuid.NewString(), payload, "op2", 422)
	call("POST", "/admin/reclaims/"+uuid.NewString()+"/preflight", `{"namespace":"sensitive-fixture"}`, "op3", 422)
	teamPath := "/teams/" + tid.String() + "/delivery/environments"
	for _, k := range []string{"token", "endpoint", "namespace", "credentials", "protection", "name", "access_level"} {
		call("POST", teamPath, `{"type_id":"`+uuid.NewString()+`","`+k+`":"sensitive-fixture"}`, "op4", 422)
	}
	call("DELETE", teamPath+"/"+uuid.NewString(), `{"expected_version":1,"confirm_name":"demo-dev"}`, "op5", 403)
	role = team.RoleDeveloper
	call("POST", teamPath, `{}`, "op6", 403)
}
