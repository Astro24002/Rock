package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestConsoleDirectLinks(t *testing.T) {
	router := gin.New()
	Register(router)
	for _, path := range []string{
		"/workbench", "/releases", "/runtime", "/observability", "/team/discovery",
		"/admin", "/admin/users", "/admin/teams", "/admin/settings", "/projects", "/projects/detail", "/workspaces", "/environments",
		"/settings/models", "/settings/credentials", "/settings/ssh-keys", "/settings/identity",
		"/system/status", "/system/commands", "/system/requests",
	} {
		t.Run(path, func(t *testing.T) {
			response := httptest.NewRecorder()
			router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
			if response.Code != http.StatusOK || !strings.HasPrefix(response.Header().Get("Content-Type"), "text/html") {
				t.Fatalf("direct link returned %d with %q", response.Code, response.Header().Get("Content-Type"))
			}
			if !strings.Contains(response.Body.String(), `src="/navigation.js"`) {
				t.Fatal("console is missing its navigation script")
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
	for _, path := range []string{"/unknown-page", "/settings/unknown", "/v1/unknown", "/missing.js"} {
		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != http.StatusNotFound || strings.Contains(response.Body.String(), "<!doctype html>") {
			t.Errorf("unknown path %s must remain 404, got %d", path, response.Code)
		}
	}
	for _, path := range []string{"/navigation.js", "/login.js"} {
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
			required := []string{`src="/login.js"`, `autocomplete="username"`}
			if path == "/register" {
				required = append(required, `id="register-form"`, `autocomplete="new-password"`, `href="/login"`)
			} else {
				required = append(required, `id="login-form"`, `autocomplete="current-password"`, `href="/register"`)
			}
			for _, required := range required {
				if !strings.Contains(body, required) {
					t.Errorf("login is missing %s", required)
				}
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
