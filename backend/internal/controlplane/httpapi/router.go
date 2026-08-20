package httpapi

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"rock/internal/controlplane/authn"
	"rock/internal/controlplane/command"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/operation"
	controlscope "rock/internal/controlplane/scope"
	"rock/internal/controlplane/team"
)

type IdentityQueries interface {
	ResolveActiveUser(context.Context, uuid.UUID) (identity.User, error)
}

type TeamQueries interface {
	ListEffectiveMemberships(context.Context, uuid.UUID) ([]team.MembershipContext, error)
	ResolveEffectiveMembership(context.Context, uuid.UUID, uuid.UUID) (team.MembershipContext, error)
}

type TeamScopeResolver interface {
	ResolveTeam(context.Context, controlscope.TeamRequest) (controlscope.RequestScope, error)
}

type PlatformRoleReader interface {
	FindEffectivePlatformAdmin(context.Context, uuid.UUID, time.Time) (team.PlatformRoleBinding, error)
}

type Clock interface {
	Now() time.Time
}

type Readiness interface {
	Ping(context.Context) error
}

type Commands interface {
	CreateTeam(context.Context, command.Actor, string, command.CreateTeam) (operation.Operation, error)
	GrantMembership(context.Context, command.Actor, string, command.GrantMembership) (operation.Operation, error)
	RevokeMembership(context.Context, command.Actor, string, command.RevokeMembership) (operation.Operation, error)
}

type Dependencies struct {
	Authenticator authn.Authenticator
	Identity      IdentityQueries
	Teams         TeamQueries
	Scope         TeamScopeResolver
	PlatformRoles PlatformRoleReader
	Clock         Clock
	Readiness     Readiness
	Commands      Commands
}

func NewRouter(dependencies Dependencies) *gin.Engine {
	router := gin.New()
	router.HandleMethodNotAllowed = true
	router.Use(requestIDMiddleware(), recoveryMiddleware())
	h := handlers{teams: dependencies.Teams, readiness: dependencies.Readiness, commands: dependencies.Commands}
	router.GET("/healthz", h.health)
	router.GET("/readyz", h.ready)

	authenticated := router.Group("/v1", authenticationMiddleware(dependencies.Authenticator, dependencies.Identity))
	authenticated.GET("/me", h.me)
	authenticated.GET("/me/teams", h.myTeams)
	teamScoped := authenticated.Group("/teams/:team_id", teamScopeMiddleware(dependencies.Scope))
	teamScoped.GET("/context", h.teamContext)
	commands := authenticated.Group("", idempotencyKeyMiddleware())
	commands.POST("/teams", platformCommandScopeMiddleware(), h.createTeam)
	teamCommands := commands.Group("/teams/:team_id", commandScopeMiddleware(dependencies.Scope, dependencies.PlatformRoles, dependencies.Clock))
	teamCommands.POST("/memberships", h.grantMembership)
	teamCommands.POST("/memberships/:membership_id/revoke", h.revokeMembership)
	router.NoRoute(func(c *gin.Context) {
		writeError(c, http.StatusNotFound, "ROUTE_NOT_FOUND", "route not found")
	})
	router.NoMethod(func(c *gin.Context) {
		writeError(c, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
	})
	return router
}
