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
	"rock/internal/controlplane/scope"
	"rock/internal/controlplane/team"
)

func TestPlatformRegistryHTTP(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { pool.Close() })
	require.NoError(t, persistence.AutoMigrateForTest(db))
	repo := persistence.NewRepository(db)
	now, actor, tid := time.Now().UTC(), uuid.New(), uuid.New()
	require.NoError(t, repo.CreateTeam(t.Context(), team.Team{ID: tid, Slug: "demo", Name: "Demo", Status: team.TeamStatusActive, ConfigVersion: 1, CreatedAt: now, UpdatedAt: now}))
	require.NoError(t, db.Exec(`INSERT INTO users (id,email,display_name,resource_username,status,profile_version,created_at,updated_at) VALUES (?,'admin@example.invalid','Admin','admin','active',1,?,?)`, actor, now, now).Error)
	h := handlers{clock: lifecycleClock{now}, platformRoles: repo, accountDirectory: repo, projectCIAccess: persistence.NewProjectCIStore(repo, nil)}
	router := gin.New()
	router.Use(requestIDMiddleware(), func(c *gin.Context) { c.Set(contextSession, session{User: identity.User{ID: actor}}) })
	registerPlatformRegistries(router.Group("/admin", h.requirePlatformAdmin), router.Group("/teams/:team_id", teamScopeMiddleware(scope.NewResolver(repo, h.clock))), h)
	call := func(method, path, body string, code int) string {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set(headerIdempotencyKey, uuid.NewString())
		if strings.HasPrefix(path, "/teams/") {
			req.Header.Set(headerTeamID, tid.String())
		}
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		require.Equal(t, code, res.Code, res.Body.String())
		if code < 400 {
			require.Equal(t, "no-store", res.Header().Get("Cache-Control"))
		}
		return res.Body.String()
	}
	const admin = "/admin/platform-registries"
	const copyBody = `{"source":"registry.example/demo/app:dev","target":"registry.example/demo/app:rc"}`
	path := "/teams/" + tid.String() + "/platform-registries"
	call("POST", admin, `{}`, 403)
	require.NoError(t, db.Exec(`INSERT INTO platform_role_bindings (id,user_id,role,scope,effective_at,grant_reference,status,version,created_at,updated_at) VALUES (?,?,'platform_admin','platform',?,'test','active',1,?,?)`, uuid.New(), actor, now.Add(-time.Hour), now, now).Error)
	call("POST", admin, `{"category":"npm","name":"Invalid","endpoint":"https://registry.example"}`, 422)
	call("POST", admin, `{"name":"Invalid","endpoint":"http://registry.example","username":"robot","password":"fixture"}`, 422)
	httpRegistry := call("POST", admin, `{"name":"HTTP","endpoint":"http://harbor.zhejianglab.com:32443/"}`, 201)
	require.Contains(t, httpRegistry, `"identifier":"harbor.zhejianglab.com:32443"`)
	call("POST", admin, `{"name":"Duplicate","endpoint":"https://harbor.zhejianglab.com:32443"}`, 409)
	created := call("POST", admin, `{"category":"image","name":"Shared","endpoint":"https://Registry.example/","expected_version":0}`, 201)
	var result struct{ Data struct{ Key string } }
	require.NoError(t, json.Unmarshal([]byte(created), &result))
	key := result.Data.Key
	require.Contains(t, created, `"identifier":"registry.example"`)
	require.Contains(t, created, `"category":"image"`)
	call("PUT", admin+"/"+key, `{"name":"Renamed","endpoint":"https://registry.example","expected_version":1}`, 200)
	call("POST", admin+"/"+key+"/grants", `{"team_id":"`+tid.String()+`","namespace":"demo","writable":true}`, 201)
	batch := func(names string, code int) string {
		return call("POST", admin+"/"+key+"/grants", `{"team_id":"`+tid.String()+`","namespaces":`+names+`}`, code)
	}
	batch(`[]`, 422)
	batch(`["a","a"]`, 422)
	batch(`["a","bad/"]`, 422)
	batch(`["a","demo"]`, 409)
	require.NotContains(t, call("GET", admin, "", 200), `"namespace":"a"`)
	var added struct{ Data []struct{ ID string } }
	require.NoError(t, json.Unmarshal([]byte(batch(`["a","custom/project"]`, 201)), &added))
	require.Len(t, added.Data, 2)
	directory := call("GET", admin, "", 200)
	require.Contains(t, directory, `"namespace":"a"`)
	require.Contains(t, directory, `"namespace":"custom/project"`)
	patch := func(teamID uuid.UUID, changes string, code int) {
		call("PATCH", admin+"/"+key+"/grants", `{"team_id":"`+teamID.String()+`",`+changes+`}`, code)
	}
	other := uuid.New()
	require.NoError(t, repo.CreateTeam(t.Context(), team.Team{ID: other, Slug: "other", Name: "Other", Status: team.TeamStatusActive, ConfigVersion: 1, CreatedAt: now, UpdatedAt: now}))
	remove := `"revoke_ids":["` + added.Data[0].ID + `"]`
	patch(tid, `"namespaces":[],"revoke_ids":[]`, 422)
	patch(other, remove, 409)
	patch(tid, `"namespaces":["new"],"revoke_ids":["`+added.Data[0].ID+`","`+uuid.NewString()+`"]`, 409)
	directory = call("GET", admin, "", 200)
	require.Contains(t, directory, `"namespace":"a"`)
	require.NotContains(t, directory, `"namespace":"new"`)
	patch(tid, `"namespaces":["new"],"writable":false,`+remove, 200)
	patch(tid, remove, 409)
	patch(tid, `"revoke_ids":["`+added.Data[1].ID+`"]`, 200)
	directory = call("GET", admin, "", 200)
	require.NotContains(t, directory, `"namespace":"a"`)
	require.NotContains(t, directory, `"namespace":"custom/project"`)
	require.Contains(t, directory, `"namespace":"new"`)
	patch(tid, `"permissions":[{"namespace":"prod"}],"writable":true`, 422)
	patch(tid, `"permissions":[{"namespace":"prod"},{"namespace":"dev","copy":true}]`, 200)
	var resultGrants struct {
		Data persistence.RegistryDirectory
	}
	require.NoError(t, json.Unmarshal([]byte(call("GET", admin, "", 200)), &resultGrants))
	permissions := map[string]bool{}
	for _, grant := range resultGrants.Data.Grants {
		permissions[grant.Namespace] = grant.Writable
	}
	require.True(t, permissions["new"])
	require.True(t, permissions["prod"])
	require.True(t, permissions["dev"])
	call("POST", admin+"/"+key+"/sync", "{}", 202)
	require.Contains(t, call("GET", admin+"/"+key+"/snapshot", "", 200), `"syncing":true`)
	call("GET", path, "", 403)
	m := team.Membership{ID: uuid.New(), TeamID: tid, UserID: actor, Role: team.RoleViewer, Status: team.MembershipStatusActive, EffectiveAt: now.Add(-time.Hour), Version: 1, CreatedAt: now, UpdatedAt: now}
	require.NoError(t, repo.CreateMembership(t.Context(), m))
	require.Contains(t, call("GET", path, "", 200), `"namespace":"demo"`)
	call("GET", path+"/"+key+"/content", "", 422)
	require.Contains(t, call("GET", path+"/"+key+"/snapshot", "", 200), `"items":[]`)
	call("POST", path+"/copies", copyBody, 403)
	_, err = repo.RevokeMembership(t.Context(), m.ID, 1, now)
	require.NoError(t, err)
	m.ID, m.Role = uuid.New(), team.RoleDeveloper
	require.NoError(t, repo.CreateMembership(t.Context(), m))
	require.Contains(t, call("POST", path+"/copies", copyBody, 202), `"status":"queued"`)
}
