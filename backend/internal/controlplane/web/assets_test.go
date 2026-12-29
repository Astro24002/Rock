package web

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestIdentityRouteConflictFailsAtRegistration(t *testing.T) {
	router := gin.New()
	router.GET("/login", func(*gin.Context) {})
	defer func() {
		failure, ok := recover().(string)
		if !ok || !strings.Contains(failure, "/login") {
			t.Fatalf("expected duplicate login route, got %q", failure)
		}
	}()
	Register(router)
}

func TestEmbeddedFonts(t *testing.T) {
	router := gin.New()
	Register(router)
	for _, path := range []string{"/inter-latin.woff2", "/jetbrains-mono-latin.woff2", "/noto-sans-sc.woff2"} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != http.StatusOK || response.Header().Get("Content-Type") != "font/woff2" || !strings.HasPrefix(response.Body.String(), "wOF2") {
			t.Errorf("%s did not serve an embedded WOFF2 font", path)
		}
		if response.Header().Get("Cache-Control") != "public, max-age=86400" {
			t.Errorf("%s should be cached for one day", path)
		}
	}
}

func TestConsoleDirectLinks(t *testing.T) {
	router := gin.New()
	Register(router)
	for _, path := range []string{
		"/workbench", "/releases", "/runtime", "/observability", "/team/discovery", "/team/environments",
		"/artifacts", "/applications", "/team/artifacts", "/team/workflows", "/admin/environment-types", "/admin/namespaces", "/admin/reclaims", "/team/overview", "/team/members", "/team/credentials",
		"/admin", "/admin/status", "/admin/users", "/admin/teams", "/admin/settings", "/projects", "/projects/detail", "/workspaces", "/environments",
		"/admin/settings/security", "/admin/settings/retention", "/admin/settings/integrations",
		"/settings/models", "/settings/credentials", "/settings/ssh-keys", "/settings/identity",
		"/system/status", "/system/commands", "/system/requests",
	} {
		t.Run(path, func(t *testing.T) {
			response := httptest.NewRecorder()
			router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
			if response.Code != http.StatusOK || !strings.HasPrefix(response.Header().Get("Content-Type"), "text/html") {
				t.Fatalf("direct link returned %d with %q", response.Code, response.Header().Get("Content-Type"))
			}
			vue := path == "/workbench" || path == "/team/environments"
			if strings.Contains(response.Body.String(), `src="/navigation.js"`) == vue || strings.Contains(response.Body.String(), `id="console"`) != vue {
				t.Fatal("unexpected console entry")
			}
			if !vue && !strings.Contains(response.Body.String(), `data-page="`+path+`"`) {
				t.Fatal("legacy route has no matching page")
			}
			if strings.Contains(response.Body.String(), `id="login-form"`) {
				t.Fatal("login form must be served separately from the workbench")
			}
			if strings.Contains(response.Body.String(), `id="token-form"`) || strings.Contains(response.Body.String(), `id="token-input"`) {
				t.Fatal("workbench must not offer identity token login")
			}
			if response.Header().Get("Cache-Control") != "no-store" || !strings.Contains(response.Header().Get("Content-Security-Policy"), "script-src 'self'") {
				t.Fatal("direct links must retain console cache and content security policies")
			}
		})
	}
	for _, path := range []string{"/unknown-page", "/settings/unknown", "/v1/unknown", "/missing.js", "/assets/missing.js", "/routes.json", "/console.html"} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != http.StatusNotFound || strings.Contains(response.Body.String(), "<!doctype html>") {
			t.Errorf("unknown path %s must remain 404, got %d", path, response.Code)
		}
	}
	for _, path := range []string{"/navigation.js", "/app.js", "/platform-namespaces.js"} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != http.StatusOK || !strings.HasPrefix(response.Header().Get("Content-Type"), "text/javascript") {
			t.Fatalf("asset %s returned %d with %q", path, response.Code, response.Header().Get("Content-Type"))
		}
	}
}

func TestLoginDirectLinks(t *testing.T) {
	router := gin.New()
	Register(router)
	for _, path := range []string{"/", "/login", "/register"} {
		t.Run(path, func(t *testing.T) {
			response := httptest.NewRecorder()
			router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
			if response.Code != http.StatusOK || !strings.HasPrefix(response.Header().Get("Content-Type"), "text/html") {
				t.Fatalf("login returned %d with %q", response.Code, response.Header().Get("Content-Type"))
			}
			body := response.Body.String()
			match := regexp.MustCompile(`src="(/assets/[\w-]+-[\w-]{8}\.js)"`).FindStringSubmatch(body)
			if len(match) != 2 || !strings.Contains(body, `id="identity"`) {
				t.Fatal("missing Vue identity entry")
			}
			script := httptest.NewRecorder()
			router.ServeHTTP(script, httptest.NewRequest(http.MethodGet, match[1], nil))
			if script.Code != 200 || !strings.Contains(script.Header().Get("Cache-Control"), "immutable") || script.Body.Len() == 0 {
				t.Fatal("missing or uncacheable identity script")
			}
			for _, forbidden := range []string{`class="app-shell"`, `class="sidebar"`, `class="topbar"`, `id="team-select"`, `data-page=`, `src="/navigation.js"`, `src="/app.js"`, `src="/accounts.js"`, `身份 Token`} {
				if strings.Contains(body, forbidden) {
					t.Errorf("login must not include workbench element %s", forbidden)
				}
			}
			if response.Header().Get("Cache-Control") != "no-store" || !strings.Contains(response.Header().Get("Content-Security-Policy"), "script-src 'self'") {
				t.Fatal("login must retain cache and content security policies")
			}
		})
	}
}
