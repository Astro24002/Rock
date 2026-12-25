package httpapi_test

import (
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
	"rock/internal/controlplane/account"
	"rock/internal/controlplane/httpapi"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/resources"
	"rock/internal/controlplane/team"
	"rock/internal/controlplane/testkit"
)

func TestPlatformAuditHTTP(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { pool.Close() })
	require.NoError(t, persistence.AutoMigrateForTest(db))
	repo := persistence.NewRepository(db)
	now := time.Now().UTC()
	clock := testkit.FixedClock{Time: now}
	var reader *fakeReader
	router := newTestRouter(t, fixture{configure: func(r *fakeReader, d *httpapi.Dependencies) {
		reader = r
		d.AccountDirectory = repo
		d.Accounts = &account.Service{Store: repo, Clock: clock}
		d.PlatformRoles = repo
		d.Clock = clock
		d.Resources = &resourceStub{t: t}
		d.ResourceHistory = &resources.History{Store: repo}
	}})
	hash, err := account.HashPassword("test-password1")
	require.NoError(t, err)
	reader.user.ResourceUsername = "audit"
	reader.user.CreatedAt = now
	reader.user.UpdatedAt = now
	require.NoError(t, repo.CreateLoginUser(t.Context(), reader.user, hash))

	var cookie *http.Cookie
	requestID := uuid.NewString()
	call := func(method, path, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "/v1/"+path, strings.NewReader(body))
		req.Header.Set("X-Rock-CSRF", "1")
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Request-ID", requestID)
		req.Header.Set("X-Forwarded-For", "203.0.113.7")
		req.Header.Set("User-Agent", "Chrome/100 sentinel")
		req.RemoteAddr = "192.0.2.1:54321"
		if cookie != nil {
			req.AddCookie(cookie)
		}
		if strings.HasPrefix(path, "teams/") {
			req.Header.Set("X-Active-Team-Id", httpTeamID.String())
		}
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		require.Equal(t, status, res.Code, res.Body.String())
		require.NotContains(t, res.Body.String(), "sentinel")
		if method == "GET" && status == 200 {
			require.Equal(t, "no-store", res.Header().Get("Cache-Control"))
		}
		return res
	}
	list := func(path string) []persistence.AuditRecord {
		t.Helper()
		var page struct{ Data persistence.AuditPage }
		require.NoError(t, json.Unmarshal(call("GET", path, "", 200).Body.Bytes(), &page))
		return page.Data.Items
	}
	call("GET", "admin/audit", "", 401)
	failed := call("POST", "auth/login", `{"email":"user@example.com","password":"sentinel"}`, 401)
	requestID = failed.Header().Get("X-Request-ID")
	call("POST", "auth/login", `{"email":"unknown@example.com","password":"sentinel"}`, 401)
	ok := call("POST", "auth/login", `{"email":"user@example.com","password":"test-password1"}`, 200)
	cookie = ok.Result().Cookies()[0]
	call("GET", "admin/logins", "", 403)
	call("GET", "admin/audit", "", 403)
	require.Len(t, list("me/logins"), 2)
	call("GET", "me/logins?actor_id="+httpUserID.String(), "", 422)
	require.NoError(t, db.Exec(`INSERT INTO platform_role_bindings (id,user_id,role,scope,effective_at,grant_reference,status,version,created_at,updated_at) VALUES (?,?,'platform_admin','platform',?,'test','active',1,?,?)`, uuid.New(), httpUserID, now.Add(-time.Hour), now, now).Error)
	logins := list("admin/logins?result=failed")
	require.Len(t, logins, 2)
	require.NotEqual(t, logins[0].RequestID, logins[1].RequestID)
	for _, v := range logins {
		require.Equal(t, "192.0.2.1", v.IP)
		call("GET", "admin/audit/"+v.ID, "", 404)
		if v.ActorID == "" {
			call("GET", "me/logins/"+v.ID, "", 404)
		}
	}
	require.Empty(t, list("admin/audit"))

	requestID = uuid.NewString()
	const history = "admin/settings/resource-history"
	call("PUT", history, `{"versions":7,"days":10,"deleted_days":3}`, 200)
	rows := list("admin/audit")
	require.Len(t, rows, 1)
	require.Equal(t, "settings.resource_history", rows[0].Action)
	require.Equal(t, requestID, rows[0].RequestID)
	require.Equal(t, "192.0.2.1", rows[0].IP)
	require.Empty(t, rows[0].After)
	var detail struct{ Data persistence.AuditRecord }
	require.NoError(t, json.Unmarshal(call("GET", "admin/audit/"+rows[0].ID, "", 200).Body.Bytes(), &detail))
	require.Equal(t, 10, detail.Data.Before["versions"])
	require.Equal(t, 7, detail.Data.After["versions"])
	call("PUT", history, `{"password":"sentinel"}`, 400)
	require.Len(t, list("admin/audit?type=settings.resource_history&result=failed"), 1)

	base := "teams/" + httpTeamID.String()
	call("GET", base+"/audit", "", 403)
	call("POST", base+"/ci-secret-refs?value=sentinel", `{"secret":"sentinel"}`, 403)
	reader.membership.Membership.Role = team.RoleAdmin
	require.NoError(t, repo.AppendPlatformAudit(t.Context(), persistence.PlatformAuditWrite{TeamID: uuid.New(), Action: "secret.reveal"}))
	own := list(base + "/audit")
	require.Len(t, own, 1)
	require.Equal(t, "denied", own[0].Result)
	require.Equal(t, httpUserID.String(), own[0].ActorID)
	require.Equal(t, httpTeamID.String(), own[0].TeamID)
	other := list("admin/audit?type=secret.reveal")
	require.Len(t, other, 1)
	call("GET", base+"/audit/"+other[0].ID, "", 404)
	call("GET", base+"/audit/"+rows[0].ID, "", 404)
	call("GET", base+"/audit/"+own[0].ID, "", 200)
	for _, q := range []string{"team_id=" + httpTeamID.String(), "limit=101", "cursor=broken", "result=failed&result=denied", "from=yesterday", "unknown=1"} {
		call("GET", base+"/audit?"+q, "", 422)
	}
	reader.membership.Membership.Role = team.RoleViewer
	call("GET", base+"/audit/"+own[0].ID, "", 403)
	uid := uuid.NewString()
	call("POST", base+"/resources/namespaces/sentinel/secrets/sentinel/"+uid+"/reveal", `{"password":"sentinel","captcha":"sentinel"}`, 403)
	call("POST", base+"/bindings/"+uid+"/rollbacks", `{"yaml":"sentinel"}`, 403)
	for _, action := range []string{"secret.reveal", "bindings.rollbacks.post"} {
		denied := list("admin/audit?result=denied&team_id=" + httpTeamID.String() + "&type=" + action)
		require.Len(t, denied, 1)
		require.Equal(t, uid, denied[0].TargetID)
		require.Equal(t, 403, denied[0].HTTPStatus)
		call("GET", "admin/audit/"+denied[0].ID, "", 200)
	}
	var stored []map[string]any
	require.NoError(t, db.Table("platform_audit_events").Find(&stored).Error)
	raw, err := json.Marshal(stored)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "sentinel")
	call("DELETE", "admin/audit/"+rows[0].ID, "", 405)
}
