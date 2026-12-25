package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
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
	"rock/internal/controlplane/projectci"
	"rock/internal/controlplane/resources"
	"rock/internal/controlplane/team"
	"rock/internal/controlplane/testkit"
)

type statusDirectory struct {
	AccountQueries
	role team.PlatformRoleBinding
}

func (d *statusDirectory) FindEffectivePlatformAdmin(context.Context, uuid.UUID, time.Time) (team.PlatformRoleBinding, error) {
	return d.role, nil
}
func (*statusDirectory) FindSystemArgoConfig(context.Context) (*projectci.ServerConfig, error) {
	return &projectci.ServerConfig{ServerURL: "private", Enabled: false}, nil
}

func TestPlatformStatusAdmin(t *testing.T) {
	t.Setenv("ROCK_PROMETHEUS_URL", "private")
	t.Setenv("ROCK_RUNTIME_OBSERVER", "false")
	now := time.Now()
	d := &statusDirectory{role: team.PlatformRoleBinding{UserID: uuid.New(), Status: team.BindingStatusActive, Role: team.PlatformRoleAdmin, Scope: team.PlatformScopePlatform, ExpiresAt: &now}}
	h := handlers{accountDirectory: d, clock: testkit.FixedClock{Time: now}, platformRoles: d, systemArgoQueries: d}
	r := gin.New()
	admin := r.Group("/v1/admin", requestIDMiddleware(), func(c *gin.Context) { c.Set(contextSession, session{User: identity.User{ID: d.role.UserID}}) }, h.requirePlatformAdmin)
	registerPlatformStatus(admin, h)
	get := func(path string, code int) string {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("GET", "/v1/admin/status"+path, nil))
		require.Equal(t, code, w.Code, w.Body.String())
		if code == 200 {
			require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		}
		require.NotContains(t, w.Body.String(), "private")
		return w.Body.String()
	}
	for _, p := range []string{"", "/tasks", "/permissions", "/logs/server"} {
		get(p, 403)
	}
	d.role.ExpiresAt = nil
	for _, p := range []string{"sidecar", "bootstrap", "server?pod=other", "migrate?namespace=system", "server?previous=true", "server?tailLines=5001", "server?tailLines=200&tailLines=500", "server?path=/etc", "server?token=x"} {
		get("/logs/"+p, 422)
	}
	for _, p := range []string{"/tasks", "/permissions"} {
		require.Contains(t, get(p, 200), "checked_at")
	}
	status := get("", 200)
	for _, want := range []string{"DISABLED", "INVALID_CONFIG", `"observer_enabled":false`, `"pending_reclaims":null`, `"uptime_seconds"`} {
		require.Contains(t, status, want)
	}
}

func TestPlatformStatusRepository(t *testing.T) {
	t.Setenv("ROCK_RUNTIME_OBSERVER", "true")
	t.Setenv("ROCK_PROMETHEUS_URL", "")
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { pool.Close() })
	require.NoError(t, persistence.AutoMigrateForTest(db))
	require.NoError(t, db.Exec("CREATE TABLE schema_migrations(version INTEGER, dirty BOOLEAN)").Error)
	require.NoError(t, db.Exec("INSERT INTO schema_migrations VALUES (64,1)").Error)
	now, actor := time.Now().UTC(), uuid.New()
	require.NoError(t, db.Exec(`INSERT INTO users (id,email,display_name,resource_username,status,profile_version,created_at,updated_at)
		VALUES (?,'private@example.invalid','private','private','active',1,?,?)`, actor, now, now).Error)
	require.NoError(t, db.Exec(`INSERT INTO platform_role_bindings (id,user_id,role,scope,effective_at,grant_reference,status,version,created_at,updated_at)
		VALUES (?,?,'platform_admin','platform',?,'test','active',1,?,?)`, uuid.New(), actor, now.Add(-time.Hour), now, now).Error)
	repo := persistence.NewRepository(db)
	require.NoError(t, repo.EnsureLoginAccount(t.Context(), actor, "private", now))
	h := handlers{accountDirectory: repo, platformRoles: repo, systemArgoQueries: repo, clock: testkit.FixedClock{Time: now}}
	router := gin.New()
	registerPlatformStatus(router.Group("/v1/admin", requestIDMiddleware(), func(c *gin.Context) {
		c.Set(contextSession, session{User: identity.User{ID: actor}})
	}, h.requirePlatformAdmin), h)
	get := func(code int) string {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("GET", "/v1/admin/status", nil))
		require.Equal(t, code, w.Code, w.Body.String())
		require.NotContains(t, w.Body.String(), "private")
		require.NotContains(t, w.Body.String(), actor.String())
		return w.Body.String()
	}
	var response struct {
		Data struct {
			Schema  int `json:"schema_version"`
			Checks  []statusCheck
			Actions json.RawMessage
		}
	}
	require.NoError(t, json.Unmarshal([]byte(get(200)), &response))
	require.Equal(t, 64, response.Data.Schema)
	require.JSONEq(t, `{"password_changed":true,"first_team":false,"first_member":false,"runtime_issues":0,"runtime_unknown":0,"pending_reclaims":0}`, string(response.Data.Actions))
	checks := map[string]statusCheck{}
	for _, check := range response.Data.Checks {
		checks[check.Name] = check
	}
	require.Equal(t, "DIRTY", checks["schema"].Reason)
	require.Equal(t, "unconfigured", checks["argo"].State)
	require.NoError(t, db.Exec("UPDATE platform_role_bindings SET expires_at=? WHERE user_id=?", now, actor).Error)
	require.NotContains(t, get(403), "actions")
}

func TestPlatformStatusMetrics(t *testing.T) {
	t.Setenv("ROCK_PROMETHEUS_URL", "")
	require.Equal(t, "unconfigured", metricsStatus(t.Context()).State)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/-/ready":
			_, _ = io.WriteString(w, "Prometheus Server is Ready.\n")
		case "/redirect/-/ready":
			http.Redirect(w, r, "/-/ready", 302)
		default:
			_, _ = io.WriteString(w, "private")
		}
	}))
	defer server.Close()
	for path, state := range map[string]string{"": "ok", "/redirect": "degraded", "/invalid": "degraded"} {
		t.Setenv("ROCK_PROMETHEUS_URL", server.URL+path)
		check := metricsStatus(t.Context())
		require.Equal(t, state, check.State)
		require.NotNil(t, check.LatencyMS)
	}
}

func TestPlatformStatusPermissionScopes(t *testing.T) {
	k := &statusCluster{namespace: "demo", pod: "demo-server-abc-xyz", client: &http.Client{Transport: statusTransport(func(*http.Request) string {
		return `{"status":{"allowed":true}}`
	})}}
	seen := map[string]bool{}
	for _, item := range k.permissions(t.Context()) {
		require.Equal(t, "ok", item.State)
		key := strings.Join([]string{item.Scope, item.Group, item.Name, item.Verb}, ":")
		require.False(t, seen[key], key)
		seen[key] = true
	}
	for _, key := range []string{"self::pods/log:get", "cluster::namespaces:delete", "cluster:networking.k8s.io:ingressclasses:list", "all:apps:deployments:patch", "all:batch:jobs:create"} {
		require.True(t, seen[key], key)
	}
	require.False(t, seen["all::secrets:list"])
	require.False(t, seen["all::configmaps:patch"])
}

type statusTransport func(*http.Request) string

func (f statusTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(f(r)))}, nil
}

func TestPlatformStatusPermissions(t *testing.T) {
	var result string
	k := statusCluster{namespace: "rock", pod: "rock-server-ab-cd", token: []byte("mount"), client: &http.Client{Transport: statusTransport(func(r *http.Request) string {
		require.Equal(t, "POST", r.Method)
		require.Equal(t, platformAPI+"/apis/authorization.k8s.io/v1/selfsubjectaccessreviews", r.URL.String())
		require.Equal(t, "Bearer mount", r.Header.Get("Authorization"))
		var req struct {
			Spec struct{ ResourceAttributes map[string]string }
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		a := req.Spec.ResourceAttributes
		if a["verb"] == "delete" {
			require.Equal(t, "namespaces", a["resource"])
			require.Empty(t, a["namespace"])
		} else {
			require.Equal(t, "pods", a["resource"])
			require.Equal(t, "log", a["subresource"])
			require.Equal(t, "rock-server-ab-cd", a["name"])
			require.Equal(t, "rock", a["namespace"])
		}
		return result
	})}}
	result = `{"status":{"allowed":true}}`
	require.Equal(t, "ok", k.review(t.Context(), "self", "", "pods/log", "get").State)
	result = `{"status":{"allowed":false,"reason":"private"}}`
	require.Equal(t, "DENIED", k.review(t.Context(), "cluster", "", "namespaces", "delete").Reason)
	for _, result = range []string{`{}`, `{"status":{"allowed":true,"evaluationError":"private"}}`, `bad`} {
		require.Equal(t, "unknown", k.review(t.Context(), "self", "", "pods/log", "get").State)
	}
}

const statusPod = `{"kind":"Pod","metadata":{"name":"demo-server-abc-xyz","namespace":"demo","uid":"original","labels":{"app.kubernetes.io/name":"rock","app.kubernetes.io/component":"server","app.kubernetes.io/instance":"demo"},"ownerReferences":[{"kind":"ReplicaSet","controller":true,"name":"demo-server-abc"}]},"spec":{"containers":[{"name":"server"}],"initContainers":[{"name":"migrate"},{"name":"wait-database"}]}}`

func TestPlatformStatusLogBoundary(t *testing.T) {
	const line = `2026-12-25T00:00:10Z {"level":"INFO","msg":"HTTP request","method":"GET","route":"/healthz","status":200,"request_id":"private","error":"private"}` + "\n"
	for _, tc := range []struct {
		name, before, after string
		access, code        int
	}{
		{"ok", statusPod, statusPod, 200, 200},
		{"wrong owner", strings.Replace(statusPod, "ReplicaSet", "Other", 1), statusPod, 200, 409},
		{"wrong release", strings.Replace(statusPod, `instance":"demo`, `instance":"other`, 1), statusPod, 200, 409},
		{"terminating", strings.Replace(statusPod, `"metadata":{`, `"metadata":{"deletionTimestamp":"now",`, 1), statusPod, 200, 409},
		{"replaced", statusPod, strings.Replace(statusPod, "original", "other", 1), 200, 409},
		{"revoked", statusPod, statusPod, 403, 403}, {"expired", statusPod, statusPod, 401, 401},
	} {
		t.Run(tc.name, func(t *testing.T) {
			opened := false
			k := &statusCluster{namespace: "demo", pod: "demo-server-abc-xyz", uid: "original", client: &http.Client{Transport: statusTransport(func(r *http.Request) string {
				require.Equal(t, "GET", r.Method)
				require.Equal(t, "Bearer mounted", r.Header.Get("Authorization"))
				require.Empty(t, r.Header.Get("Cookie"))
				const path = "/api/v1/namespaces/demo/pods/demo-server-abc-xyz"
				if r.URL.Path == path+"/log" {
					opened = true
					require.Equal(t, "container=server&follow=true&tailLines=200&timestamps=true", r.URL.RawQuery)
					return strings.Repeat(line, 201) + "private\n"
				}
				require.Equal(t, path, r.URL.Path)
				if opened {
					return tc.after
				}
				return tc.before
			})}, token: []byte("mounted")}
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest("GET", "/", nil)
			c.Request.Header.Set("Accept", "text/event-stream")
			c.Request.Header.Set("Cookie", "private")
			code := k.stream(c, "server", 200, func(context.Context) int { return tc.access })
			require.Equal(t, tc.code, code)
			if tc.before != statusPod {
				require.False(t, opened)
			}
			if code != 200 {
				require.Empty(t, w.Body.String())
				return
			}
			require.Equal(t, "text/event-stream", w.Header().Get("Content-Type"))
			require.NotContains(t, w.Body.String(), "private")
			require.Equal(t, 199, strings.Count(w.Body.String(), "GET /healthz 200"))
			require.Contains(t, w.Body.String(), `"truncated":true`)
		})
	}
	for _, container := range []string{"wait-database", "migrate", "server"} {
		require.NotContains(t, safeServiceLine(container, "2026-12-25T00:00:10Z error: private"), "private")
	}
}

func TestPlatformStatusLogRevocationDuringFollow(t *testing.T) {
	reader, writer := io.Pipe()
	defer reader.Close()
	defer writer.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	const line = "2026-12-25T00:00:10Z no change\n"
	go func() {
		_, _ = io.WriteString(writer, line)
	}()
	var delivered []string
	code := readServiceLogs(ctx, reader, "migrate", 200, true, func(batch *resources.DiagnosticLog) int {
		if len(delivered) > 0 {
			return 403
		}
		delivered = append(delivered, batch.Logs)
		_, err := io.WriteString(writer, line)
		require.NoError(t, err)
		return 200
	})
	require.Equal(t, 403, code)
	require.Equal(t, []string{"2026-12-25T00:00:10Z INFO no change"}, delivered)
}
