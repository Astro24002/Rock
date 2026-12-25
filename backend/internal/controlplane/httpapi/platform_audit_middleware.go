package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"rock/internal/controlplane/persistence"
	controlscope "rock/internal/controlplane/scope"
)

// Must wrap recovery, body limits, authentication and all role checks.
func platformAuditMiddleware(directory AccountQueries) gin.HandlerFunc {
	repo, _ := directory.(*persistence.Repository)
	return func(c *gin.Context) {
		path := c.FullPath()
		if repo == nil || !strings.HasPrefix(path, "/v1/") {
			return
		}
		read := c.Request.Method == http.MethodGet
		if read && !strings.Contains(path, "/logs") && c.Param("action") != "logs" && !strings.HasSuffix(path, "/ssh-connection") {
			return
		}
		// Login failures can also be recorded inside the account transaction.
		// Never let a client reuse a previous request ID to suppress an attempt.
		login := path == "/v1/auth/login" || path == "/v1/auth/initial-password"
		if id, err := uuid.Parse(requestIDFrom(c)); login || err != nil || id == uuid.Nil || id.String() != requestIDFrom(c) {
			id := uuid.NewString()
			c.Set(contextRequestID, id)
			c.Header(headerRequestID, id)
		}
		c.Request = c.Request.WithContext(accountContext(c))
		c.Next()
		status := c.Writer.Status()
		if c.GetString(contextErrorCode) == "PANIC" {
			status = 500
		}
		if status < 400 && recordedInTransaction(path) {
			return
		}
		if status < 400 && read && (c.Param("action") == "logs" || strings.HasSuffix(path, "/instances/:uid/logs")) {
			return
		}
		event := persistence.PlatformAuditWrite{HTTPStatus: status, Result: "succeeded"}
		switch {
		case status == 202:
			event.Result = "pending"
		case status == 401 || status == 403 || status == 429:
			event.Result = "denied"
		case status >= 400:
			event.Result = "failed"
		}
		value, _ := c.Get(contextSession)
		if current, ok := value.(session); ok {
			event.ActorID = current.User.ID
		}
		value, _ = c.Get(contextScope)
		if current, ok := value.(controlscope.RequestScope); ok && current.ActiveTeamID != nil {
			event.TeamID = *current.ActiveTeamID
		} else if status < 400 {
			event.TeamID, _ = uuid.Parse(c.Param("team_id"))
		}
		// Only template segments and validated object UUIDs. Never persist URL,
		// query, raw UA, credentials, session handles, payloads or error strings.
		parts := []string{}
		for _, part := range strings.Split(strings.TrimPrefix(path, "/v1/"), "/") {
			if strings.HasPrefix(part, ":") {
				if (part == ":uid" || part == ":id" || strings.HasSuffix(part, "_id")) && part != ":team_id" && !strings.HasPrefix(path, "/v1/me/sessions") {
					if id, err := uuid.Parse(c.Param(part[1:])); err == nil {
						event.TargetID = id
					}
				}
			} else if part != "admin" && part != "me" && !(part == "teams" && strings.Contains(path, "/:team_id/")) {
				parts = append(parts, part)
			}
		}
		event.Action = strings.Join(append(parts, strings.ToLower(c.Request.Method)), ".")
		switch path {
		case "/v1/auth/login", "/v1/auth/initial-password":
			event.Action = "login"
			if c.GetString(contextErrorCode) == "PASSWORD_CHANGE_REQUIRED" {
				event.Result = "pending"
			}
		case "/v1/teams/:team_id/resources/namespaces/:namespace/secrets/:name/:uid/reveal":
			event.Action = "secret.reveal"
		case "/v1/admin/settings/resource-history":
			event.Action = "settings.resource_history"
		}
		ctx, cancel := context.WithTimeout(context.WithoutCancel(c.Request.Context()), 2*time.Second)
		defer cancel()
		if err := repo.RecordPlatformRequest(ctx, event, c.GetString(contextIdempotencyKey)); err != nil {
			slog.Error("platform audit write failed", "request_id", requestIDFrom(c))
		}
	}
}

func recordedInTransaction(path string) bool {
	switch path {
	case "/v1/auth/login", "/v1/auth/initial-password", "/v1/auth/logout", "/v1/me/password",
		"/v1/admin/settings/general", "/v1/admin/settings/security", "/v1/admin/settings/retention",
		"/v1/admin/settings/resource-history", "/v1/admin/namespace-grants/:namespace":
		return true
	}
	return strings.HasPrefix(path, "/v1/admin/users") || strings.HasPrefix(path, "/v1/me/sessions")
}
