package httpapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"rock/internal/controlplane/account"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/team"
)

type TeamInviteeQueries interface {
	FindTeamInvitee(context.Context, string) (persistence.AccountUser, error)
}

func requireRole(allow func(team.Role) bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		s := scopeFrom(c)
		if s.ActiveTeamID == nil || s.MembershipRole == nil || !allow(*s.MembershipRole) {
			writeError(c, http.StatusForbidden, "TEAM_ROLE_REQUIRED", "当前团队角色无权执行此操作")
			c.Abort()
			return
		}
		c.Next()
	}
}

var requireDelivery = requireRole(team.Role.CanDeliver)
var requireDevelopment = requireRole(team.Role.CanDevelop)
var requireRelease = requireRole(func(r team.Role) bool { return r.Has(team.RoleRelease) })
var requirePrivileged = requireRole(team.Role.Privileged)

func requireTeamAdmin(c *gin.Context) {
	scope := scopeFrom(c)
	if scope.ActiveTeamID == nil || scope.MembershipRole == nil || !scope.MembershipRole.Has(team.RoleAdmin) {
		writeError(c, http.StatusForbidden, "TEAM_ADMIN_REQUIRED", "team administrator required")
		c.Abort()
		return
	}
	c.Next()
}

func (h handlers) listTeamMembers(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if h.accountDirectory == nil {
		writeError(c, 503, "ACCOUNTS_UNAVAILABLE", "team members unavailable")
		return
	}
	values, err := h.accountDirectory.ListAccountMemberships(c.Request.Context(), *scopeFrom(c).ActiveTeamID)
	if err != nil {
		writeError(c, 500, "INTERNAL_ERROR", "internal server error")
		return
	}
	if values == nil {
		values = []persistence.AccountMembership{}
	}
	writeSuccess(c, 200, values)
}

func (h handlers) findTeamInvitee(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if h.teamInvitees == nil {
		writeError(c, 503, "ACCOUNTS_UNAVAILABLE", "user lookup unavailable")
		return
	}
	email, err := account.NormalizeEmail(c.Query("email"))
	if err != nil {
		writeError(c, 400, "INVALID_COMMAND", "valid email required")
		return
	}
	user, err := h.teamInvitees.FindTeamInvitee(c.Request.Context(), email)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		writeError(c, 404, "USER_NOT_FOUND", "user not found")
		return
	}
	if err != nil {
		writeError(c, 500, "INTERNAL_ERROR", "internal server error")
		return
	}
	writeSuccess(c, 200, gin.H{"id": user.ID, "display_name": user.DisplayName, "email": user.Email})
}
