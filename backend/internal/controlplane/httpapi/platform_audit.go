package httpapi

import (
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"rock/internal/controlplane/persistence"
)

func registerPlatformAudit(admin, teamScoped, authenticated *gin.RouterGroup, h handlers) {
	repo, _ := h.accountDirectory.(*persistence.Repository)
	for _, route := range []struct {
		group       *gin.RouterGroup
		path, scope string
	}{
		{admin, "/audit", "admin"}, {admin, "/logins", "logins"},
		{teamScoped.Group("", requireTeamAdmin), "/audit", "team"}, {authenticated, "/me/logins", "personal"},
	} {
		handle := func(c *gin.Context) { servePlatformAudit(c, repo, route.scope) }
		route.group.GET(route.path, handle)
		route.group.GET(route.path+"/:audit_id", handle)
	}
}

func parseAuditFilter(c *gin.Context, scope string) (persistence.AuditFilter, string, error) {
	f := persistence.AuditFilter{Viewer: sessionFrom(c).User.ID, Scope: scope, Limit: 50}
	if scope == "team" {
		f.TeamID = *scopeFrom(c).ActiveTeamID
	}
	q, err := url.ParseQuery(c.Request.URL.RawQuery)
	invalid := persistence.ErrAuditFilter
	if err != nil || (c.Param("audit_id") != "" && len(q) > 0) {
		return f, "", invalid
	}
	for k, values := range q {
		if len(values) != 1 {
			return f, "", invalid
		}
		v := strings.TrimSpace(values[0])
		if v == "" || len(v) > 512 {
			return f, "", invalid
		}
		switch k {
		case "from", "until":
			t, err := time.Parse(time.RFC3339, v)
			if err != nil {
				return f, "", invalid
			}
			if k == "from" {
				f.From = t.UTC()
			} else {
				f.Until = t.UTC()
			}
		case "team_id", "actor_id":
			id, err := uuid.Parse(v)
			if err != nil || id == uuid.Nil || scope == "personal" {
				return f, "", invalid
			}
			if k == "team_id" {
				if scope != "admin" {
					return f, "", invalid
				}
				f.TeamID = id
			} else {
				f.ActorID = id
			}
		case "user":
			if scope == "personal" {
				return f, "", invalid
			}
			f.User = v
		case "team":
			if scope != "admin" {
				return f, "", invalid
			}
			f.Team = v
		case "type":
			f.Type = strings.ToLower(v)
		case "result":
			switch v {
			case "succeeded", "failed", "denied", "pending":
				f.Result = v
			default:
				return f, "", invalid
			}
		case "limit":
			f.Limit, err = strconv.Atoi(v)
			if err != nil || f.Limit < 1 || f.Limit > 100 {
				return f, "", invalid
			}
		case "cursor":
		default:
			return f, "", invalid
		}
	}
	return f, q.Get("cursor"), nil
}

func servePlatformAudit(c *gin.Context, repo *persistence.Repository, scope string) {
	c.Header("Cache-Control", "no-store")
	if repo == nil {
		writeError(c, 503, "AUDIT_UNAVAILABLE", "audit unavailable")
		return
	}
	f, cursor, err := parseAuditFilter(c, scope)
	detail := c.Param("audit_id")
	var page persistence.AuditPage
	if err == nil {
		page, err = repo.PlatformAudit(c.Request.Context(), f, cursor, detail)
	}
	switch {
	case errors.Is(err, persistence.ErrAuditFilter):
		writeError(c, 422, "INVALID_AUDIT_FILTER", "invalid audit filter or cursor")
	case errors.Is(err, gorm.ErrRecordNotFound):
		writeError(c, 404, "AUDIT_NOT_FOUND", "audit record not found")
	case err != nil:
		writeError(c, 503, "AUDIT_UNAVAILABLE", "audit unavailable")
	case detail != "":
		writeSuccess(c, 200, page.Items[0])
	default:
		writeSuccess(c, 200, page)
	}
}
