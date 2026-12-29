package web

import (
	"embed"
	"encoding/json"
	"io/fs"
	"net/http"

	"github.com/gin-gonic/gin"
)

//go:embed assets/* dist/index.html dist/console.html dist/routes.json dist/assets/*.js
var assets embed.FS

func Register(router gin.IRoutes, workspaceFormSources ...string) {
	formAction := "'self'"
	if len(workspaceFormSources) > 0 && workspaceFormSources[0] != "" {
		formAction += " " + workspaceFormSources[0]
	}
	file := func(name, contentType, cache string) gin.HandlerFunc {
		return func(c *gin.Context) {
			content, err := assets.ReadFile(name)
			if err != nil {
				c.Status(http.StatusInternalServerError)
				return
			}
			c.Header("X-Content-Type-Options", "nosniff")
			c.Header("Cache-Control", cache)
			policy := "default-src 'self'; script-src 'self'; style-src 'self'; connect-src 'self'; base-uri 'none'; form-action " + formAction + "; frame-ancestors 'none'"
			if name == "dist/index.html" || name == "dist/console.html" {
				policy += "; img-src 'self' data:"
			}
			c.Header("Content-Security-Policy", policy)
			c.Header("Referrer-Policy", "no-referrer")
			c.Data(http.StatusOK, contentType, content)
		}
	}
	var pages []struct{ Path, Entry string }
	manifest, err := assets.ReadFile("dist/routes.json")
	if err != nil || json.Unmarshal(manifest, &pages) != nil || len(pages) == 0 {
		panic("invalid frontend route manifest")
	}
	entries := map[string]string{"identity": "dist/index.html", "console": "dist/console.html", "legacy": "assets/index.html"}
	for _, page := range pages {
		name, ok := entries[page.Entry]
		if !ok {
			panic("unknown frontend entry: " + page.Entry)
		}
		router.GET(page.Path, file(name, "text/html; charset=utf-8", "no-store"))
	}
	scripts, err := fs.Glob(assets, "dist/assets/*.js")
	if err != nil || len(scripts) == 0 {
		panic("missing frontend build")
	}
	for _, name := range scripts {
		router.GET(name[len("dist"):], file(name, "text/javascript; charset=utf-8", "public, max-age=31536000, immutable"))
	}
	serve := func(name, contentType string) gin.HandlerFunc {
		return file("assets/"+name, contentType, "no-store")
	}
	router.GET("/navigation.js", serve("navigation.js", "text/javascript; charset=utf-8"))
	router.GET("/accounts.js", serve("accounts.js", "text/javascript; charset=utf-8"))
	router.GET("/account-devices.js", serve("account-devices.js", "text/javascript; charset=utf-8"))
	router.GET("/deployment-keys.js", serve("deployment-keys.js", "text/javascript; charset=utf-8"))
	router.GET("/team-administration.js", serve("team-administration.js", "text/javascript; charset=utf-8"))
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
	for _, name := range []string{"project-overview", "project-outputs", "discovery", "telemetry", "team-lifecycle", "platform-environments", "platform-namespaces", "platform-registries", "platform-settings", "platform-status", "platform-audit"} {
		router.GET("/"+name+".js", serve(name+".js", "text/javascript; charset=utf-8"))
		router.GET("/"+name+".css", serve(name+".css", "text/css; charset=utf-8"))
	}
	router.GET("/rock-icons.js", serve("rock-icons.js", "text/javascript; charset=utf-8"))
	router.GET("/workbench.js", serve("workbench.js", "text/javascript; charset=utf-8"))
	router.GET("/workbench.css", serve("workbench.css", "text/css; charset=utf-8"))
	router.GET("/system-argo.js", serve("system-argo.js", "text/javascript; charset=utf-8"))
	router.GET("/project-quotas.js", serve("project-quotas.js", "text/javascript; charset=utf-8"))
	router.GET("/history-settings.js", serve("history-settings.js", "text/javascript; charset=utf-8"))
	router.GET("/environment-registry.js", serve("environment-registry.js", "text/javascript; charset=utf-8"))
	router.GET("/styles.css", serve("styles.css", "text/css; charset=utf-8"))
	router.GET("/select.js", serve("select.js", "text/javascript; charset=utf-8"))
	for _, font := range []string{"inter-latin.woff2", "jetbrains-mono-latin.woff2", "noto-sans-sc.woff2"} {
		router.GET("/"+font, file("assets/"+font, "font/woff2", "public, max-age=86400"))
	}
	router.GET("/Inter-OFL.txt", serve("Inter-OFL.txt", "text/plain; charset=utf-8"))
	router.GET("/JetBrainsMono-OFL.txt", serve("JetBrainsMono-OFL.txt", "text/plain; charset=utf-8"))
	router.GET("/NotoSansSC-OFL.txt", serve("NotoSansSC-OFL.txt", "text/plain; charset=utf-8"))
}
