package web

import (
	"embed"
	"io/fs"
	"net/http"

	"github.com/gin-gonic/gin"
)

//go:embed assets/*
var assets embed.FS

func Register(router gin.IRoutes, workspaceFormSources ...string) {
	formAction := "'self'"
	if len(workspaceFormSources) > 0 && workspaceFormSources[0] != "" {
		formAction += " " + workspaceFormSources[0]
	}
	files, err := fs.Sub(assets, "assets")
	if err != nil {
		panic("control plane web assets are unavailable")
	}
	serve := func(name, contentType string) gin.HandlerFunc {
		return func(c *gin.Context) {
			content, err := fs.ReadFile(files, name)
			if err != nil {
				c.Status(http.StatusInternalServerError)
				return
			}
			c.Header("X-Content-Type-Options", "nosniff")
			c.Header("Cache-Control", "no-store")
			c.Header("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self'; connect-src 'self'; base-uri 'none'; form-action "+formAction+"; frame-ancestors 'none'")
			c.Header("Referrer-Policy", "no-referrer")
			c.Data(http.StatusOK, contentType, content)
		}
	}
	for _, path := range []string{"/", "/login"} {
		router.GET(path, serve("login.html", "text/html; charset=utf-8"))
	}
	router.GET("/register", serve("register.html", "text/html; charset=utf-8"))
	for _, path := range []string{
		"/workbench", "/releases", "/applications", "/runtime", "/artifacts", "/team/artifacts", "/team/workflows", "/team/environments", "/team/deployments",
		"/admin", "/admin/users", "/admin/teams", "/admin/settings", "/team/overview", "/team/members", "/team/credentials", "/projects", "/projects/detail", "/workspaces", "/environments",
		"/settings/models", "/settings/credentials", "/settings/ssh-keys", "/settings/identity",
		"/system/status", "/system/commands", "/system/requests", "/observability", "/team/discovery",
	} {
		router.GET(path, serve("index.html", "text/html; charset=utf-8"))
	}
	router.GET("/login.js", serve("login.js", "text/javascript; charset=utf-8"))
	router.GET("/navigation.js", serve("navigation.js", "text/javascript; charset=utf-8"))
	router.GET("/accounts.js", serve("accounts.js", "text/javascript; charset=utf-8"))
	router.GET("/deployment-keys.js", serve("deployment-keys.js", "text/javascript; charset=utf-8"))
	router.GET("/team-administration.js", serve("team-administration.js", "text/javascript; charset=utf-8"))
	router.GET("/team-delivery.js", serve("team-delivery.js", "text/javascript; charset=utf-8"))
	router.GET("/yaml-browser.js", serve("yaml-browser.js", "text/javascript; charset=utf-8"))
	router.GET("/yaml-LICENSE.txt", serve("yaml-LICENSE.txt", "text/plain; charset=utf-8"))
	router.GET("/workflow-manifest.js", serve("workflow-manifest.js", "text/javascript; charset=utf-8"))
	router.GET("/app.js", serve("app.js", "text/javascript; charset=utf-8"))
	router.GET("/ssh.js", serve("ssh.js", "text/javascript; charset=utf-8"))
	router.GET("/environment-checks.js", serve("environment-checks.js", "text/javascript; charset=utf-8"))
	router.GET("/environment-builds.js", serve("environment-builds.js", "text/javascript; charset=utf-8"))
	router.GET("/credentials.js", serve("credentials.js", "text/javascript; charset=utf-8"))
	router.GET("/ai-models.js", serve("ai-models.js", "text/javascript; charset=utf-8"))
	router.GET("/project-repository.js", serve("project-repository.js", "text/javascript; charset=utf-8"))
	router.GET("/repository-browser.js", serve("repository-browser.js", "text/javascript; charset=utf-8"))
	router.GET("/project-ci.js", serve("project-ci.js", "text/javascript; charset=utf-8"))
	router.GET("/artifact-registry.js", serve("artifact-registry.js", "text/javascript; charset=utf-8"))
	router.GET("/artifact-catalog.js", serve("artifact-catalog.js", "text/javascript; charset=utf-8"))
	router.GET("/applications.js", serve("applications.js", "text/javascript; charset=utf-8"))
	router.GET("/runtime.js", serve("runtime.js", "text/javascript; charset=utf-8"))
	for _, name := range []string{"discovery", "telemetry"} {
		router.GET("/"+name+".js", serve(name+".js", "text/javascript; charset=utf-8"))
		router.GET("/"+name+".css", serve(name+".css", "text/css; charset=utf-8"))
	}
	router.GET("/rock-icons.js", serve("rock-icons.js", "text/javascript; charset=utf-8"))
	router.GET("/workbench.js", serve("workbench.js", "text/javascript; charset=utf-8"))
	router.GET("/workbench.css", serve("workbench.css", "text/css; charset=utf-8"))
	router.GET("/system-argo.js", serve("system-argo.js", "text/javascript; charset=utf-8"))
	router.GET("/project-quotas.js", serve("project-quotas.js", "text/javascript; charset=utf-8"))
	router.GET("/environment-registry.js", serve("environment-registry.js", "text/javascript; charset=utf-8"))
	router.GET("/styles.css", serve("styles.css", "text/css; charset=utf-8"))
	router.GET("/noto-sans-sc.woff2", serve("noto-sans-sc.woff2", "font/woff2"))
	router.GET("/NotoSansSC-OFL.txt", serve("NotoSansSC-OFL.txt", "text/plain; charset=utf-8"))
}
