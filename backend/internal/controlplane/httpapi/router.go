package httpapi

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"rock/internal/controlplane/account"
	"rock/internal/controlplane/authn"
	"rock/internal/controlplane/command"
	"rock/internal/controlplane/devenvironment"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/project"
	"rock/internal/controlplane/projectci"
	"rock/internal/controlplane/repobrowse"
	"rock/internal/controlplane/resources"
	controlscope "rock/internal/controlplane/scope"
	"rock/internal/controlplane/team"
	controlweb "rock/internal/controlplane/web"
	"rock/internal/controlplane/workspace"
	"rock/internal/controlplane/workspaceaccess"
)

type IdentityQueries interface {
	ResolveActiveUser(context.Context, uuid.UUID) (identity.User, error)
}

type TeamQueries interface {
	ListEffectiveMemberships(context.Context, uuid.UUID) ([]team.MembershipContext, error)
	ResolveEffectiveMembership(context.Context, uuid.UUID, uuid.UUID) (team.MembershipContext, error)
	ListWorkspaceOwners(context.Context, uuid.UUID) ([]team.WorkspaceOwner, error)
}

type ProjectQueries interface {
	ProjectQuota(context.Context, uuid.UUID) (project.Quota, error)
	SetProjectQuota(context.Context, uuid.UUID, project.Quota) error
	ListProjects(context.Context, uuid.UUID) ([]project.Project, error)
	ProjectActivity(context.Context, uuid.UUID, []project.Project) (map[string]*project.Activity, error)
}

type WorkspaceQueries interface {
	ListWorkspaces(context.Context, uuid.UUID, uuid.UUID) ([]workspace.Workspace, error)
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

type ProjectCommands interface {
	CreateProject(context.Context, command.Actor, string, command.CreateProject) (operation.Operation, error)
	UpdateProjectDefaultEnvironment(context.Context, command.Actor, string, command.UpdateProjectDefaultEnvironment) (operation.Operation, error)
}

type WorkspaceCommands interface {
	CreateWorkspace(context.Context, command.Actor, string, command.CreateWorkspace) (operation.Operation, error)
	UpdateWorkspaceNote(context.Context, command.Actor, string, command.UpdateWorkspaceNote) (operation.Operation, error)
	RetryWorkspace(context.Context, command.Actor, string, command.RetryWorkspace) (operation.Operation, error)
	ChangeWorkspaceLifecycle(context.Context, command.Actor, string, command.WorkspaceLifecycle) (operation.Operation, error)
}

type DevelopmentEnvironmentQueries interface {
	ListDevelopmentEnvironments(context.Context, uuid.UUID) ([]devenvironment.Environment, error)
	FindDevelopmentEnvironment(context.Context, uuid.UUID) (devenvironment.Environment, error)
	ListDevelopmentEnvironmentVersions(context.Context, uuid.UUID) ([]devenvironment.Version, error)
	FindDevelopmentEnvironmentVersion(context.Context, uuid.UUID) (devenvironment.Version, error)
}

type DevelopmentEnvironmentCommands interface {
	CreateDevelopmentEnvironment(context.Context, command.Actor, string, command.CreateDevelopmentEnvironment) (operation.Operation, error)
	CreateDevelopmentEnvironmentVersion(context.Context, command.Actor, string, command.CreateDevelopmentEnvironmentVersion) (operation.Operation, error)
}

type Dependencies struct {
	HeadlampDisabled               bool
	Resources                      ResourceReader
	ResourceStore                  ResourceStore
	ResourceCreator                ResourceCreator
	ResourceEditor                 ResourceEditor
	ResourceHistory                *resources.History
	NamespaceStore                 NamespaceStore
	NamespaceReader                NamespaceReader
	HeadlampURL                    string
	HeadlampTokenFile              string
	RuntimeLogs                    bool
	Telemetry                      TelemetryQueries
	DiscoveryStore                 DiscoveryStore
	DirectDeployments              bool
	ApplicationQueries             ApplicationQueries
	ApplicationCommands            ApplicationCommands
	SystemArgoQueries              SystemArgoQueries
	SystemArgoCommands             SystemArgoCommands
	ProjectCIQueries               ProjectCIQueries
	ProjectCICommands              ProjectCICommands
	ProjectCIAccess                ProjectCIAccess
	ProjectCIClient                *projectci.ArgoClient
	ProjectCILogs                  projectci.LogReader
	RepositoryBrowser              *repobrowse.Service
	TeamInvitees                   TeamInviteeQueries
	DeploymentKeys                 DeploymentKeyQueries
	DeploymentKeyCommands          DeploymentKeyCommands
	Accounts                       *account.Service
	AccountDirectory               AccountQueries
	AccountCommands                AccountCommands
	PublicOrigin                   string
	Models                         ModelQueries
	ModelCommands                  ModelCommands
	EnvironmentRegistryPrefix      string
	ProjectCredentialCommands      ProjectCredentialCommands
	Credentials                    CredentialQueries
	CredentialCommands             CredentialCommands
	EnvironmentBuilds              EnvironmentBuildQueries
	EnvironmentBuildCommands       EnvironmentBuildCommands
	EnvironmentChecks              EnvironmentCheckQueries
	EnvironmentCheckCommands       EnvironmentCheckCommands
	SSHKeys                        SSHKeyQueries
	SSHKeyCommands                 SSHKeyCommands
	Authenticator                  authn.Authenticator
	Identity                       IdentityQueries
	Teams                          TeamQueries
	Scope                          TeamScopeResolver
	PlatformRoles                  PlatformRoleReader
	Clock                          Clock
	Readiness                      Readiness
	Commands                       Commands
	Projects                       ProjectQueries
	ProjectCommands                ProjectCommands
	Workspaces                     WorkspaceQueries
	WorkspaceCommands              WorkspaceCommands
	WorkspaceAccess                *workspaceaccess.Service
	DevelopmentEnvironments        DevelopmentEnvironmentQueries
	DevelopmentEnvironmentCommands DevelopmentEnvironmentCommands
}

func NewRouter(dependencies Dependencies) *gin.Engine {
	router := gin.New()
	router.HandleMethodNotAllowed = true
	router.Use(requestIDMiddleware(), accessLogMiddleware(slog.Default()), recoveryMiddleware(), limitRequestBody)
	h := handlers{
		nativeResources:    dependencies.Resources != nil,
		headlampVisible:    !dependencies.HeadlampDisabled,
		headlampEnabled:    !dependencies.HeadlampDisabled && dependencies.HeadlampURL != "",
		runtimeLogsEnabled: dependencies.RuntimeLogs,
		telemetry:          dependencies.Telemetry,
		discoveryStore:     dependencies.DiscoveryStore,
		appQueries:         dependencies.ApplicationQueries, appCommands: dependencies.ApplicationCommands, directDeployments: dependencies.DirectDeployments,
		systemArgoQueries: dependencies.SystemArgoQueries, systemArgoCommands: dependencies.SystemArgoCommands,
		projectCIQueries: dependencies.ProjectCIQueries, projectCICommands: dependencies.ProjectCICommands, projectCIAccess: dependencies.ProjectCIAccess, projectCIClient: dependencies.ProjectCIClient,
		ciLogReader:       dependencies.ProjectCILogs,
		repositoryBrowser: dependencies.RepositoryBrowser,
		teamInvitees:      dependencies.TeamInvitees,
		deploymentKeys:    dependencies.DeploymentKeys, deploymentKeyCommands: dependencies.DeploymentKeyCommands,
		accounts: dependencies.Accounts, accountDirectory: dependencies.AccountDirectory, accountCommands: dependencies.AccountCommands, publicOrigin: dependencies.PublicOrigin, platformRoles: dependencies.PlatformRoles, clock: dependencies.Clock,
		models: dependencies.Models, modelCommands: dependencies.ModelCommands,
		environmentRegistryPrefix: dependencies.EnvironmentRegistryPrefix,
		projectCredentialCommands: dependencies.ProjectCredentialCommands,
		credentials:               dependencies.Credentials, credentialCommands: dependencies.CredentialCommands,
		environmentBuilds: dependencies.EnvironmentBuilds, environmentBuildCommands: dependencies.EnvironmentBuildCommands,
		environmentChecks: dependencies.EnvironmentChecks, environmentCheckCommands: dependencies.EnvironmentCheckCommands,
		sshKeys: dependencies.SSHKeys, sshKeyCommands: dependencies.SSHKeyCommands,
		teams: dependencies.Teams, readiness: dependencies.Readiness, commands: dependencies.Commands,
		projects: dependencies.Projects, projectCommands: dependencies.ProjectCommands,
		workspaces: dependencies.Workspaces, workspaceCommands: dependencies.WorkspaceCommands,
		workspaceAccess:         dependencies.WorkspaceAccess,
		developmentEnvironments: dependencies.DevelopmentEnvironments, developmentEnvironmentCommands: dependencies.DevelopmentEnvironmentCommands,
	}
	router.GET("/healthz", h.health)
	router.GET("/readyz", h.ready)
	formSource := ""
	if dependencies.WorkspaceAccess != nil && dependencies.WorkspaceAccess.Config.Enabled() {
		formSource = dependencies.WorkspaceAccess.Config.FormSource()
	}
	controlweb.Register(router, formSource)
	login := &loginHandlers{handlers: h, pending: make(map[[32]byte]initialChange)}
	router.POST("/v1/auth/login", loginRateLimit(), login.login)
	router.POST("/v1/auth/initial-password", loginRateLimit(), login.initialPassword)
	router.GET("/v1/auth/registration", func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		writeSuccess(c, 200, gin.H{"enabled": false})
	})
	router.POST("/v1/auth/register", func(c *gin.Context) {
		writeError(c, 403, "REGISTRATION_DISABLED", "registration is disabled")
	})
	if h.headlampEnabled {
		registerHeadlamp(router, dependencies)
	}
	router.GET("/v1/auth/session", h.browserSession)
	router.POST("/v1/auth/logout", h.logout)

	authenticated := router.Group("/v1", authenticationMiddleware(dependencies.Authenticator, dependencies.Identity, dependencies.Accounts, dependencies.PublicOrigin))
	authenticated.POST("/me/password", h.changePassword)
	authenticated.PUT("/me/default-team", h.setDefaultTeam)
	admin := authenticated.Group("/admin", h.requirePlatformAdmin)
	admin.GET("/overview", h.adminOverview)
	admin.GET("/users", h.listAccountUsers)
	admin.GET("/settings/argo", h.getSystemArgo)
	if dependencies.ResourceHistory != nil {
		admin.GET("/settings/resource-history", historyPolicy(dependencies.ResourceHistory.Store))
		admin.PUT("/settings/resource-history", historyPolicy(dependencies.ResourceHistory.Store))
	}
	admin.GET("/settings/project-quotas/:team_id", h.adminProjectQuota)
	admin.PUT("/settings/project-quotas/:team_id", h.adminProjectQuota)
	admin.PATCH("/settings/argo", idempotencyKeyMiddleware(), platformCommandScopeMiddleware(), h.configureSystemArgo)
	admin.POST("/settings/argo/check", idempotencyKeyMiddleware(), platformCommandScopeMiddleware(), h.checkSystemArgo)
	admin.GET("/deployment-keys", h.listDeploymentKeys)
	admin.POST("/deployment-keys", idempotencyKeyMiddleware(), platformCommandScopeMiddleware(), h.generateDeploymentKey)
	admin.POST("/deployment-keys/:key_id/revoke", idempotencyKeyMiddleware(), platformCommandScopeMiddleware(), h.revokeDeploymentKey)
	admin.GET("/teams", h.listAccountTeams)
	admin.GET("/teams/:team_id/memberships", h.listAccountMemberships)
	admin.POST("/users", idempotencyKeyMiddleware(), platformCommandScopeMiddleware(), h.createAccountUser)
	authenticated.GET("/me", h.me)
	authenticated.GET("/me/ssh-keys", h.listSSHKeys)
	authenticated.GET("/me/teams", h.myTeams)
	teamScoped := authenticated.Group("/teams/:team_id", teamScopeMiddleware(dependencies.Scope))
	if dependencies.NamespaceStore != nil && dependencies.NamespaceReader != nil {
		manage := namespaceHandler(dependencies)
		admin.GET("/namespaces", manage)
		admin.GET("/namespace-grants", manage)
		admin.PUT("/namespace-grants/:namespace", manage)
		admin.DELETE("/namespace-grants/:namespace", manage)
		teamScoped.GET("/namespace-grants", requireTeamAdmin, manage)
		teamScoped.PUT("/namespace-grants/:namespace", requireTeamAdmin, manage)
	}
	teamScoped.GET("/applications", h.applications)
	teamScoped.GET("/runtime", h.runtimeOverview)
	if h.nativeResources {
		read := resourceHandler(dependencies)
		teamScoped.GET("/resources/namespaces", read)
		teamScoped.GET("/resources/namespaces/:namespace/:kind", read)
		teamScoped.GET("/resources/namespaces/:namespace/:kind/:name/:uid/:action", read)
		teamScoped.GET("/resources/namespaces/:namespace/:kind/:name/:uid/:action/:container", read)
		if dependencies.Accounts != nil {
			fields := &secretFields{d: dependencies, pending: make(map[[32]byte]fieldChallenge)}
			byUser := func(c *gin.Context) string { return scopeFrom(c).ActorUserID.String() }
			secret := teamScoped.Group("/resources/namespaces/:namespace/secrets/:name/:uid", requireDevelopment)
			secret.POST("/challenge", passwordRateLimit(byUser), fields.challenge)
			secret.POST("/reveal", passwordRateLimit(byUser), fields.reveal)
		}
		if dependencies.ResourceCreator != nil {
			teamScoped.POST("/resources/namespaces/:namespace/preflight", requireDevelopment, createResources(dependencies, true))
			teamScoped.POST("/resources/namespaces/:namespace/create", requireDevelopment, createResources(dependencies, false))
		}
		if dependencies.ResourceEditor != nil {
			edit := teamScoped.Group("/resources/namespaces/:namespace/:kind/:name/:uid/changes", requireDevelopment)
			edit.POST("/preflight", editResource(dependencies, true))
			edit.POST("/apply", editResource(dependencies, false))
		}
	}
	discovery := teamScoped.Group("/discovery", requireTeamAdmin)
	discovery.GET("/targets/:target_id", h.discovery("preview"))
	discovery.GET("/imports", h.discovery("list"))
	discovery.POST("/imports", idempotencyKeyMiddleware(), h.discovery("import"))
	discovery.POST("/imports/:import_id/handover", idempotencyKeyMiddleware(), h.discovery("handover"))
	discovery.POST("/imports/:import_id/approve", idempotencyKeyMiddleware(), h.discovery("approve"))
	discovery.DELETE("/imports/:import_id", idempotencyKeyMiddleware(), h.discovery("remove"))
	teamScoped.GET("/deployments", h.deploymentFeed)
	teamScoped.GET("/bindings/:binding_id/instances/:uid/logs", requireDelivery, h.runtimeLogs)
	teamScoped.GET("/bindings/:binding_id/runtime", h.runtimeOverview)
	teamScoped.GET("/bindings/:binding_id/telemetry", h.telemetryWindow)
	teamScoped.GET("/bindings/:binding_id/events", h.runtimeEvents)
	teamScoped.GET("/bindings/:binding_id/events/:event_id", h.runtimeEventDetail)
	teamScoped.GET("/applications/:app_id", h.applications)
	teamScoped.GET("/applications/:app_id/bindings", h.bindings)
	teamScoped.POST("/applications/:app_id/bindings", requireTeamAdmin, idempotencyKeyMiddleware(), h.bindings)
	teamScoped.POST("/bindings/:binding_id/config-versions", requireTeamAdmin, idempotencyKeyMiddleware(), h.bindings)
	teamScoped.POST("/bindings/:binding_id/plan", requireDelivery, h.deploymentPlan)
	teamScoped.POST("/bindings/:binding_id/maintenance-plan", requireDelivery, h.deploymentPlan)
	teamScoped.POST("/bindings/:binding_id/maintenance", requireDelivery, idempotencyKeyMiddleware(), h.requestDeployment)
	teamScoped.POST("/bindings/:binding_id/deployments", requireDelivery, idempotencyKeyMiddleware(), h.requestDeployment)
	teamScoped.POST("/bindings/:binding_id/rollbacks", requireDelivery, idempotencyKeyMiddleware(), h.requestDeployment)
	teamScoped.GET("/bindings/:binding_id/deployments", h.deploymentHistory)
	teamScoped.GET("/deployments/:deployment_id", h.deploymentHistory)
	teamScoped.POST("/deployments/:deployment_id/promotion-preview", requireRelease, h.promotionPreview)
	teamScoped.GET("/approvals/pending", requireRelease, h.pendingReviews)
	teamScoped.GET("/deployments/:deployment_id/approvals", requireRelease, h.approvalList)
	teamScoped.POST("/deployments/:deployment_id/approvals", requireRelease, idempotencyKeyMiddleware(), h.approvalCommand("request"))
	teamScoped.POST("/approvals/:approval_id/decision", requireRelease, idempotencyKeyMiddleware(), h.approvalCommand("decision"))
	teamScoped.GET("/delivery/environments/:id/approval-policy", requireTeamAdmin, h.approvalPolicy)
	teamScoped.PUT("/delivery/environments/:id/approval-policy", requireTeamAdmin, idempotencyKeyMiddleware(), h.approvalCommand("policy"))
	teamScoped.GET("/deployments/:deployment_id/verifications", h.deploymentVerification)
	teamScoped.POST("/deployments/:deployment_id/verifications", requireDelivery, idempotencyKeyMiddleware(), h.deploymentVerification)
	teamScoped.GET("/applications/:app_id/releases/:revision", h.release)
	teamScoped.POST("/applications/:app_id/releases", idempotencyKeyMiddleware(), h.release)
	teamScoped.POST("/applications", idempotencyKeyMiddleware(), h.saveApplication)
	teamScoped.PATCH("/applications/:app_id", idempotencyKeyMiddleware(), h.saveApplication)
	teamScoped.GET("/artifact-registry", h.teamRegistry)
	teamScoped.PUT("/artifact-registry", requireTeamAdmin, h.saveTeamRegistry)
	teamScoped.GET("/artifact-registry/content", h.registryContent)
	teamScoped.GET("/artifacts", h.artifacts)
	teamScoped.GET("/artifacts/:artifact_id", h.artifacts)
	teamScoped.GET("/projects/:project_id/artifact-origins", h.projectOrigins)
	teamScoped.GET("/verifications/:verification_id", h.getVerification)
	teamScoped.GET("/memberships", requireTeamAdmin, h.listTeamMembers)
	teamScoped.GET("/invitee", requireTeamAdmin, h.findTeamInvitee)
	teamScoped.GET("/projects/:project_id/workspaces/:workspace_id/ssh-connection", h.workspaceSSHConnection)
	teamScoped.GET("/context", h.teamContext)
	teamScoped.GET("/credentials", h.listCredentials)
	teamScoped.GET("/model-providers", h.listModelProviders)
	teamScoped.GET("/model-bindings", h.listModelBindings)
	teamScoped.GET("/model-bindings/:binding_id/checks", h.listModelChecks)
	teamScoped.GET("/development-environment-build-settings", h.environmentBuildSettings)
	teamScoped.GET("/workspace-owners", h.listWorkspaceOwners)
	teamScoped.GET("/projects", h.listProjects)
	teamScoped.GET("/projects/:project_id/repository", h.browseRepository("inspect"))
	teamScoped.GET("/projects/:project_id/ci/configuration", h.projectCIConfig)
	teamScoped.GET("/projects/:project_id/ci/runs", h.listProjectCI)
	teamScoped.GET("/projects/:project_id/ci/runs/:run_id", h.getProjectCI)
	teamScoped.GET("/projects/:project_id/ci/runs/:run_id/logs", requireDelivery, h.projectCILogs)
	teamScoped.GET("/projects/:project_id/repository/tree", h.browseRepository("tree"))
	teamScoped.GET("/projects/:project_id/repository/blob", h.browseRepository("blob"))
	teamScoped.GET("/projects/:project_id/workspaces", h.listWorkspaces)
	teamScoped.POST("/projects/:project_id/workspaces/:workspace_id/ide-ticket", h.workspaceIDETicket)
	teamScoped.GET("/development-environments", h.listDevelopmentEnvironments)
	teamScoped.GET("/development-environments/:environment_id/builds", h.listEnvironmentBuilds)
	teamScoped.GET("/development-environments/:environment_id/versions", h.listDevelopmentEnvironmentVersions)
	teamScoped.GET("/development-environment-versions/:version_id", h.getDevelopmentEnvironmentVersion)
	teamScoped.GET("/development-environment-versions/:version_id/checks", h.listEnvironmentChecks)
	commands := authenticated.Group("", idempotencyKeyMiddleware())
	commands.POST("/me/ssh-keys", h.registerSSHKey)
	commands.POST("/me/ssh-keys/:key_id/revoke", h.revokeSSHKey)
	commands.POST("/teams", platformCommandScopeMiddleware(), h.createTeam)
	commands.POST("/development-environments", platformCommandScopeMiddleware(), h.createDevelopmentEnvironment)
	commands.POST("/development-environments/:environment_id/builds", platformCommandScopeMiddleware(), h.buildEnvironmentVersion)
	commands.POST("/development-environments/:environment_id/versions", platformCommandScopeMiddleware(), h.createDevelopmentEnvironmentVersion)
	commands.POST("/development-environment-versions/:version_id/checks", platformCommandScopeMiddleware(), h.checkEnvironmentVersion)
	membershipCommands := commands.Group("/teams/:team_id", membershipScopeMiddleware(dependencies.Scope))
	teamCommands := commands.Group("/teams/:team_id", teamScopeMiddleware(dependencies.Scope))
	membershipCommands.POST("/memberships", h.grantMembership)
	teamCommands.POST("/credentials", h.registerCredential)
	teamCommands.POST("/model-providers", h.createModelProvider)
	teamCommands.POST("/model-bindings", h.createModelBinding)
	teamCommands.POST("/model-bindings/:binding_id/checks", h.checkModelBinding)
	teamCommands.POST("/credentials/:credential_id/revoke", h.revokeCredential)
	membershipCommands.POST("/memberships/:membership_id/revoke", h.revokeMembership)
	teamCommands.POST("/projects/:project_id/workspaces", h.createWorkspace)
	teamCommands.PATCH("/projects/:project_id/default-environment", h.updateProjectDefaultEnvironment)
	teamCommands.PATCH("/projects/:project_id/repository-credential", h.updateProjectRepositoryCredential)
	ciCommands := teamScoped.Group("", idempotencyKeyMiddleware())
	ciCommands.POST("/artifact-origins/:origin_id/verifications", h.verifyArtifact)
	ciCommands.PATCH("/projects/:project_id/ci/configuration", h.configureProjectCI)
	ciCommands.POST("/projects/:project_id/ci/runs", h.runProjectCI)
	ciCommands.POST("/projects/:project_id/ci/runs/:run_id/cancel", h.cancelProjectCI)
	ciCommands.POST("/projects/:project_id/ci/check", requireDelivery, h.checkProjectCI)
	ciCommands.POST("/projects/:project_id/ci/preview", requireDevelopment, h.previewProjectCI)
	teamScoped.GET("/projects/:project_id/ci/templates", requireDevelopment, h.listProjectCITemplates)
	teamScoped.GET("/workflows", requireTeamAdmin, h.teamWorkflows)
	teamScoped.GET("/delivery", requirePrivileged, h.teamDelivery("list"))
	teamScoped.POST("/delivery/environments", requireTeamAdmin, h.teamDelivery("environment"))
	teamScoped.PUT("/delivery/environments/:id", requireTeamAdmin, h.teamDelivery("environment"))
	teamScoped.DELETE("/delivery/environments/:id", requireTeamAdmin, h.teamDelivery("environment"))
	teamScoped.POST("/delivery/targets", requireTeamAdmin, h.teamDelivery("target"))
	teamScoped.PUT("/delivery/targets/:id", requireTeamAdmin, h.teamDelivery("target"))
	teamScoped.DELETE("/delivery/targets/:id", requireTeamAdmin, h.teamDelivery("target"))
	teamScoped.POST("/delivery/targets/:id/check", requireTeamAdmin, h.teamDelivery("check"))
	teamScoped.GET("/ci-secret-refs", requireDevelopment, h.teamCISecretRefs)
	teamScoped.POST("/ci-secret-refs", requireTeamAdmin, h.teamCISecretRefs)
	teamScoped.POST("/ci-secret-refs/remove", requireTeamAdmin, h.teamCISecretRefs)
	teamScoped.PUT("/ci-secret-refs/:original", requireTeamAdmin, h.teamCISecretRefs)
	teamScoped.PUT("/credentials/:credential_id", requireTeamAdmin, h.teamCredentialAction)
	teamScoped.POST("/credentials/:credential_id/map", requireTeamAdmin, h.teamCredentialAction)
	teamScoped.DELETE("/credentials/:credential_id", requireTeamAdmin, h.teamCredentialAction)
	teamScoped.GET("/workflow-definitions", requireTeamAdmin, h.listWorkflowDefinitions)
	teamScoped.GET("/workflow-definitions/:name", requireTeamAdmin, h.readWorkflowDefinition)
	teamScoped.POST("/workflow-definitions", requireTeamAdmin, h.createWorkflowDefinition)
	teamScoped.PUT("/workflow-definitions/:name", requireTeamAdmin, h.updateWorkflowDefinition)
	teamCommands.PATCH("/projects/:project_id/workspaces/:workspace_id/note", h.updateWorkspaceNote)
	teamCommands.POST("/projects/:project_id/workspaces/:workspace_id/retry", h.retryWorkspace)
	teamCommands.POST("/projects/:project_id/workspaces/:workspace_id/pause", h.workspaceLifecycle("pause"))
	teamCommands.POST("/projects/:project_id/workspaces/:workspace_id/resume", h.workspaceLifecycle("resume"))
	teamCommands.POST("/projects/:project_id/workspaces/:workspace_id/recycle", h.workspaceLifecycle("recycle"))
	teamCommands.POST("/development-environments", h.createDevelopmentEnvironment)
	teamCommands.POST("/development-environments/:environment_id/builds", h.buildEnvironmentVersion)
	teamCommands.POST("/development-environments/:environment_id/versions", h.createDevelopmentEnvironmentVersion)
	teamCommands.POST("/development-environment-versions/:version_id/checks", h.checkEnvironmentVersion)
	commands.POST("/teams/:team_id/projects", requireTeamContextHeader(), teamScopeMiddleware(dependencies.Scope), h.createProject)
	router.NoRoute(func(c *gin.Context) {
		writeError(c, http.StatusNotFound, "ROUTE_NOT_FOUND", "route not found")
	})
	router.NoMethod(func(c *gin.Context) {
		writeError(c, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "method not allowed")
	})
	return router
}
