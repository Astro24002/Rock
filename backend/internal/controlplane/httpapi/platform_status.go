package httpapi

import (
	"context"
	"io"
	"net/http"
	"os"
	"regexp"
	"runtime/debug"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/telemetry"
)

// Set by -ldflags -X in release builds. VCS time is not build time.
var platformVersion, platformCommit, platformBuiltAt string
var processStart = time.Now()

type statusCheck struct {
	Name      string    `json:"name"`
	State     string    `json:"state"`
	Reason    string    `json:"reason"`
	CheckedAt time.Time `json:"checked_at"`
	LatencyMS *int64    `json:"latency_ms,omitempty"`
}

func checkResult(name, state, reason string, start time.Time) statusCheck {
	result := statusCheck{Name: name, State: state, Reason: reason, CheckedAt: time.Now().UTC()}
	if !start.IsZero() {
		ms := time.Since(start).Milliseconds()
		result.LatencyMS = &ms
	}
	return result
}

func platformBuild() gin.H {
	v, commit := platformVersion, platformCommit
	if info, ok := debug.ReadBuildInfo(); ok {
		if v == "" {
			v = info.Main.Version
		}
		for _, s := range info.Settings {
			if s.Key == "vcs.revision" && commit == "" {
				commit = s.Value
			}
		}
	}
	out := gin.H{"uptime_seconds": int64(time.Since(processStart) / time.Second)}
	if regexp.MustCompile(`^v?[0-9]+\.[0-9]+\.[0-9]+([-+][a-zA-Z0-9.+-]{1,64})?$`).MatchString(v) {
		out["version"] = v
	}
	if regexp.MustCompile(`^[0-9a-f]{7,64}$`).MatchString(commit) {
		out["commit"] = commit
	}
	if at, err := time.Parse(time.RFC3339, platformBuiltAt); err == nil {
		out["built_at"] = at.UTC()
	}
	return out
}

func registerPlatformStatus(admin *gin.RouterGroup, h handlers) {
	r, _ := h.accountDirectory.(*persistence.Repository)
	status := admin.Group("/status", func(c *gin.Context) { c.Header("Cache-Control", "no-store") })
	status.GET("", func(c *gin.Context) {
		ctx, cancel := context.WithTimeout(c.Request.Context(), 6*time.Second)
		defer cancel()
		observe := observerEnabled()
		data := gin.H{"build": platformBuild(), "observer_enabled": observe}
		db, schema := checkResult("database", "unknown", "UNAVAILABLE", time.Time{}), checkResult("schema", "unknown", "UNAVAILABLE", time.Time{})
		var actions persistence.PlatformActions
		if r != nil {
			start := time.Now()
			// Reserve time for the other probes even if the database stalls.
			dbCtx, done := context.WithTimeout(ctx, 1500*time.Millisecond)
			defer done()
			if r.Ping(dbCtx) != nil {
				db = checkResult("database", "error", "UNAVAILABLE", start)
			} else {
				db = checkResult("database", "ok", "OK", start)
				start = time.Now()
				if version, dirty, err := r.PlatformSchema(dbCtx); err == nil {
					data["schema_version"] = version
					schema = checkResult("schema", "ok", "CLEAN", start)
					if dirty {
						schema.State, schema.Reason = "error", "DIRTY"
					}
				} else {
					schema = checkResult("schema", "unknown", "UNAVAILABLE", start)
				}
				actions = r.PlatformActions(dbCtx, sessionFrom(c).User.ID, h.clock.Now().UTC(), observe)
			}
		}
		data["actions"] = actions
		data["checks"] = []statusCheck{db, schema, platformClusterCheck(ctx), h.argoStatus(ctx), metricsStatus(ctx)}
		writeSuccess(c, 200, data)
	})
	status.GET("/tasks", func(c *gin.Context) {
		writeSuccess(c, 200, gin.H{"items": persistence.PlatformTaskStatus(h.clock.Now().UTC(), observerEnabled(), h.directDeployments)})
	})
	status.GET("/permissions", platformPermissions)
	status.GET("/logs/:container", h.platformLogs)
}

func observerEnabled() bool { return os.Getenv("ROCK_RUNTIME_OBSERVER") == "true" }

func (h handlers) argoStatus(parent context.Context) statusCheck {
	ctx, cancel := context.WithTimeout(parent, 1500*time.Millisecond)
	defer cancel()
	unknown := checkResult("argo", "unknown", "UNAVAILABLE", time.Time{})
	if h.systemArgoQueries == nil {
		return unknown
	}
	cfg, err := h.systemArgoQueries.FindSystemArgoConfig(ctx)
	if err != nil {
		return unknown
	}
	if cfg == nil {
		return checkResult("argo", "unconfigured", "NOT_CONFIGURED", time.Time{})
	}
	if !cfg.Enabled {
		return checkResult("argo", "disabled", "DISABLED", time.Time{})
	}
	if h.projectCIAccess == nil || h.projectCIClient == nil {
		return unknown
	}
	in, err := h.projectCIAccess.SystemArgoInput(ctx)
	defer clear(in.Token)
	if err != nil || !in.Run.Configuration.Enabled {
		return unknown
	}
	start := time.Now()
	if h.projectCIClient.CheckServer(ctx, in) != nil {
		return checkResult("argo", "degraded", "CHECK_FAILED", start)
	}
	return checkResult("argo", "ok", "OK", start)
}

func metricsStatus(parent context.Context) statusCheck {
	base := os.Getenv("ROCK_PROMETHEUS_URL")
	if base == "" {
		return checkResult("prometheus", "unconfigured", "NOT_CONFIGURED", time.Time{})
	}
	if _, err := telemetry.New(base, "", ""); err != nil {
		return checkResult("prometheus", "error", "INVALID_CONFIG", time.Time{})
	}
	ctx, cancel := context.WithTimeout(parent, 1500*time.Millisecond)
	defer cancel()
	client := http.Client{Transport: &http.Transport{DisableKeepAlives: true, MaxResponseHeaderBytes: 32768}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(base, "/")+"/-/ready", nil)
	if err != nil {
		return checkResult("prometheus", "error", "INVALID_CONFIG", time.Time{})
	}
	start := time.Now()
	res, err := client.Do(req)
	if err == nil {
		defer res.Body.Close()
		body, err := io.ReadAll(io.LimitReader(res.Body, 256))
		if err == nil && res.StatusCode == 200 && strings.TrimSpace(string(body)) == "Prometheus Server is Ready." {
			return checkResult("prometheus", "ok", "OK", start)
		}
	}
	return checkResult("prometheus", "degraded", "CHECK_FAILED", start)
}
