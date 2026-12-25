package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"rock/internal/controlplane/account"
	"rock/internal/controlplane/authn"
	"rock/internal/controlplane/bootstrap"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/testkit"
)

func TestAccountLoginAdministrationAndTeamIsolation(t *testing.T) {
	t.Setenv("ROCK_CONTROL_PLANE_PUBLIC_ORIGIN", "http://example.com")
	now := time.Now().UTC()
	clock := &testkit.FixedClock{Time: now}
	db, err := gorm.Open(sqlite.Open("file:"+uuid.NewString()+"?mode=memory&cache=shared&_foreign_keys=on"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { sqlDB.Close() })
	require.NoError(t, persistence.AutoMigrateForTest(db))
	repo := persistence.NewRepository(db)
	manifest := bootstrap.Manifest{PlatformAdmin: true, GrantReference: "account-test"}
	manifest.User.ID, manifest.Team.ID = uuid.New(), uuid.New()
	manifest.User.Email, manifest.User.DisplayName, manifest.Team.Slug, manifest.Team.Name = "admin@example.com", "Administrator", "first-team", "First team"
	_, err = bootstrap.NewService(repo, clock).Apply(context.Background(), manifest)
	require.NoError(t, err)
	password := "account-test-password-7294"
	hash, err := account.HashPassword(password)
	require.NoError(t, err)
	require.NoError(t, repo.EnsureLoginAccount(context.Background(), manifest.User.ID, hash, now))
	vault, err := credential.NewVault(credential.Keyring{ActiveKeyID: "test", Keys: map[string][]byte{"test": bytes.Repeat([]byte{1}, 32)}, IdempotencyKey: bytes.Repeat([]byte{2}, 32)})
	require.NoError(t, err)
	router := buildRouterWithVault(repo, testkit.Authenticator{Token: "existing-bearer", Principal: authn.Principal{Subject: manifest.User.ID, AuthenticatedAt: now, ExpiresAt: now.Add(time.Hour)}}, clock, vault)
	request := func(method, path string, body any, cookie *http.Cookie, origin string, keys ...string) *httptest.ResponseRecorder {
		var data []byte
		if body != nil {
			data, err = json.Marshal(body)
			require.NoError(t, err)
		}
		r := httptest.NewRequest(method, path, bytes.NewReader(data))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("X-Rock-CSRF", "1")
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		r.Header.Set("Idempotency-Key", uuid.NewString())
		if len(keys) > 0 {
			r.Header.Set("Idempotency-Key", keys[0])
		}
		if cookie != nil {
			r.AddCookie(cookie)
		}
		response := httptest.NewRecorder()
		router.ServeHTTP(response, r)
		return response
	}
	decode := func(response *httptest.ResponseRecorder) map[string]any {
		var body map[string]any
		require.NoError(t, json.Unmarshal(response.Body.Bytes(), &body))
		return body
	}
	login := func(email, password string) *http.Cookie {
		response := request("POST", "/v1/auth/login", map[string]string{"email": email, "password": password}, nil, "http://example.com")
		require.Equal(t, 200, response.Code, response.Body.String())
		cookies := response.Result().Cookies()
		require.Len(t, cookies, 1)
		cookie := cookies[0]
		require.True(t, cookie.HttpOnly)
		require.Equal(t, http.SameSiteStrictMode, cookie.SameSite)
		require.Equal(t, "/", cookie.Path)
		require.NotContains(t, response.Body.String(), cookie.Value)
		return cookie
	}
	require.Equal(t, 401, request("GET", "/v1/admin/users", nil, nil, "").Code)
	require.Equal(t, 401, request("GET", "/v1/admin/overview", nil, nil, "").Code)
	require.Equal(t, 403, request("POST", "/v1/auth/login", map[string]string{"email": manifest.User.Email, "password": password}, nil, "https://attacker.invalid").Code)
	wrong := request("POST", "/v1/auth/login", map[string]string{"email": manifest.User.Email, "password": "wrong-password"}, nil, "http://example.com")
	require.Equal(t, 401, wrong.Code)
	unknown := request("POST", "/v1/auth/login", map[string]string{"email": "missing@example.com", "password": "wrong-password"}, nil, "http://example.com")
	require.Equal(t, decode(wrong)["error"], decode(unknown)["error"])
	admin := login(manifest.User.Email, password)
	for _, cookie := range []*http.Cookie{nil, admin} {
		r := httptest.NewRequest("GET", "/v1/me", nil)
		r.Header.Set("Authorization", "Bearer existing-bearer")
		if cookie != nil {
			r.AddCookie(cookie)
		}
		response := httptest.NewRecorder()
		router.ServeHTTP(response, r)
		require.Equal(t, 401, response.Code, "identity tokens must not authenticate the application")
	}
	me := decode(request("GET", "/v1/me", nil, admin, ""))["data"].(map[string]any)
	require.Equal(t, true, me["platform_admin"])
	require.Equal(t, 403, request("POST", "/v1/teams", map[string]string{"slug": "csrf-team", "name": "CSRF"}, admin, "https://attacker.invalid").Code)
	create := map[string]string{"email": "new-user@example.com", "display_name": "New user", "resource_username": "new-user", "password": "new-user-password-7392"}
	require.Equal(t, 400, request("POST", "/v1/admin/users", create, admin, "http://example.com").Code)
	create["team_id"], create["role"] = manifest.Team.ID.String(), "viewer"
	created := request("POST", "/v1/admin/users", create, admin, "http://example.com", "new-account-key")
	require.Equal(t, 200, created.Code, created.Body.String())
	userID := decode(created)["data"].(map[string]any)["user_id"].(string)
	directory := request("GET", "/v1/admin/users?q=new-user", nil, admin, "")
	require.Equal(t, 200, directory.Code, directory.Body.String())
	require.Contains(t, directory.Body.String(), `"has_team":true`)
	replay := request("POST", "/v1/admin/users", create, admin, "http://example.com", "new-account-key")
	require.Equal(t, 200, replay.Code, replay.Body.String())
	require.Equal(t, decode(created)["data"], decode(replay)["data"])
	modified := map[string]string{"email": create["email"], "display_name": create["display_name"], "resource_username": create["resource_username"], "password": "different-user-password-8212"}
	modified["team_id"], modified["role"] = create["team_id"], create["role"]
	require.Equal(t, 409, request("POST", "/v1/admin/users", modified, admin, "http://example.com", "new-account-key").Code)
	require.Equal(t, 409, request("POST", "/v1/admin/users", create, admin, "http://example.com").Code)
	user := login(create["email"], create["password"])
	require.Equal(t, 403, request("GET", "/v1/admin/overview", nil, user, "").Code)
	overview := request("GET", "/v1/admin/overview", nil, admin, "")
	require.Equal(t, http.StatusOK, overview.Code, overview.Body.String())
	require.Equal(t, "no-store", overview.Header().Get("Cache-Control"))
	require.Equal(t, map[string]any{
		"request_id": overview.Header().Get("X-Request-ID"),
		"data": map[string]any{
			"users": 2.0, "teams": 1.0, "projects": 0.0, "applications": 0.0, "environments": 0.0,
			"builds_succeeded_24h": 0.0, "builds_failed_24h": 0.0, "deployments_succeeded_24h": 0.0, "deployments_failed_24h": 0.0,
		},
	}, decode(overview))
	require.Equal(t, 403, request("GET", "/v1/admin/users", nil, user, "").Code)
	require.Equal(t, 403, request("POST", "/v1/admin/users", create, user, "http://example.com").Code)
	registration := map[string]string{"email": " Registered@Example.COM ", "display_name": "Registered user", "password": "123456"}
	require.Equal(t, 403, request("POST", "/v1/auth/register", registration, nil, "https://attacker.invalid").Code)
	registered := request("POST", "/v1/auth/register", registration, nil, "http://example.com")
	require.Equal(t, 403, registered.Code, registered.Body.String())
	require.NotContains(t, registered.Body.String(), registration["password"])
	require.Empty(t, registered.Result().Cookies())
	require.Equal(t, false, decode(request("GET", "/v1/me", nil, user, ""))["data"].(map[string]any)["platform_admin"])
	teams := decode(request("GET", "/v1/me/teams", nil, user, ""))["data"].([]any)
	require.Len(t, teams, 1)
	require.Equal(t, "viewer", teams[0].(map[string]any)["role"])
	require.Equal(t, true, teams[0].(map[string]any)["is_default"])
	membershipID := teams[0].(map[string]any)["membership_id"].(string)
	teamRequest := httptest.NewRequest("POST", "/v1/teams/"+manifest.Team.ID.String()+"/projects", strings.NewReader(`{"slug":"denied","repository_url":"https://example.com/rock/repo.git"}`))
	teamRequest.AddCookie(user)
	teamRequest.Header.Set("Origin", "http://example.com")
	teamRequest.Header.Set("X-Rock-CSRF", "1")
	teamRequest.Header.Set("Content-Type", "application/json")
	teamRequest.Header.Set("Idempotency-Key", uuid.NewString())
	teamRequest.Header.Set("X-Active-Team-Id", manifest.Team.ID.String())
	denied := httptest.NewRecorder()
	router.ServeHTTP(denied, teamRequest)
	require.Equal(t, 403, denied.Code, denied.Body.String())
	revoke := func() *httptest.ResponseRecorder {
		return request("POST", "/v1/teams/"+manifest.Team.ID.String()+"/memberships/"+membershipID+"/revoke", map[string]int{"expected_version": 1}, admin, "http://example.com")
	}
	require.Equal(t, 200, request("POST", "/v1/teams", map[string]string{"slug": "other", "name": "Other"}, admin, "http://example.com").Code)
	var other string
	require.NoError(t, db.Table("teams").Select("id").Where("slug='other'").Scan(&other).Error)
	setDefault := func(id string) *httptest.ResponseRecorder {
		return request("PUT", "/v1/me/default-team", map[string]string{"team_id": id}, user, "http://example.com")
	}
	require.Equal(t, 403, setDefault(other).Code)
	grant := request("POST", "/v1/teams/"+other+"/memberships", map[string]string{"user_id": userID, "role": "developer"}, admin, "http://example.com")
	require.Equal(t, 200, grant.Code, grant.Body.String())
	require.Equal(t, 200, setDefault(other).Code)
	list := decode(request("GET", "/v1/me/teams", nil, user, ""))["data"].([]any)
	require.Len(t, list, 2)
	for _, v := range list {
		m := v.(map[string]any)
		require.Equal(t, m["team_id"] == other, m["is_default"])
	}
	require.Equal(t, 200, setDefault(manifest.Team.ID.String()).Code)
	revoked := revoke()
	require.Equal(t, 200, revoked.Code)
	remaining := decode(request("GET", "/v1/me/teams", nil, user, ""))["data"].([]any)
	require.Len(t, remaining, 1)
	require.Equal(t, true, remaining[0].(map[string]any)["is_default"])
	require.Equal(t, 403, setDefault(manifest.Team.ID.String()).Code)
	lastID := remaining[0].(map[string]any)["membership_id"].(string)
	require.Equal(t, 200, request("POST", "/v1/teams/"+other+"/memberships/"+lastID+"/revoke", map[string]int{"expected_version": 1}, admin, "http://example.com").Code)
	require.Equal(t, []any{}, decode(request("GET", "/v1/me/teams", nil, user, ""))["data"])
	require.Equal(t, 403, setDefault(other).Code)
	require.Equal(t, 403, request("GET", "/v1/admin/overview", nil, user, "").Code)
	for _, cookie := range []*http.Cookie{admin, user} {
		req := httptest.NewRequest("GET", "/v1/teams/"+other+"/projects", nil)
		req.AddCookie(cookie)
		req.Header.Set("X-Active-Team-Id", other)
		resp := httptest.NewRecorder()
		router.ServeHTTP(resp, req)
		require.Equal(t, 403, resp.Code, resp.Body.String())
	}
	self := request("POST", "/v1/teams/"+other+"/memberships", map[string]any{"user_id": manifest.User.ID, "roles": []string{"viewer", "release_manager", "developer"}}, admin, "http://example.com", "self-grant")
	require.Equal(t, 200, self.Code, self.Body.String())
	var events int64
	require.NoError(t, db.Table("operations").Where("idempotency_key = ? AND team_id = ? AND actor_user_id = target_user_id AND actor_user_id = ? AND status = 'succeeded' AND scope_type = 'platform'", "self-grant", other, manifest.User.ID).Count(&events).Error)
	require.Equal(t, int64(1), events)
	m, err := repo.FindEffectiveMembership(t.Context(), manifest.User.ID, uuid.MustParse(other), now)
	require.NoError(t, err)
	require.Equal(t, "developer,release_manager", string(m.Membership.Role))
	second := login(create["email"], create["password"])
	require.Equal(t, []any{}, decode(request("GET", "/v1/me/teams", nil, second, ""))["data"])
	changed := request("POST", "/v1/me/password", map[string]string{"current_password": create["password"], "new_password": "changed-user-password-8821"}, user, "http://example.com")
	require.Equal(t, 200, changed.Code, changed.Body.String())
	require.Equal(t, 401, request("GET", "/v1/me", nil, user, "").Code)
	require.Equal(t, 401, request("GET", "/v1/me", nil, second, "").Code)
	old := request("POST", "/v1/auth/login", map[string]string{"email": create["email"], "password": create["password"]}, nil, "http://example.com")
	require.Equal(t, 401, old.Code)
	user = login(create["email"], "changed-user-password-8821")
	require.Equal(t, 200, request("POST", "/v1/auth/logout", map[string]any{}, user, "http://example.com").Code)
	require.Equal(t, 401, request("GET", "/v1/me", nil, user, "").Code)
	clock.Time = now.Add(9 * time.Hour)
	require.Equal(t, 401, request("GET", "/v1/me", nil, admin, "").Code)
	var payloads []struct{ CommandPayload string }
	require.NoError(t, db.Table("operations").Select("command_payload").Find(&payloads).Error)
	for _, value := range payloads {
		require.NotContains(t, value.CommandPayload, create["password"])
		require.NotContains(t, value.CommandPayload, password)
		require.NotContains(t, value.CommandPayload, "$2a$")
	}
}
