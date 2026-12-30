package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"rock/internal/controlplane/account"
	"rock/internal/controlplane/authorization"
	"rock/internal/controlplane/command"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/project"
	"rock/internal/controlplane/projectci"
	"rock/internal/controlplane/repobrowse"
	"rock/internal/controlplane/team"
	"rock/internal/controlplane/workspace"
	"rock/internal/controlplane/workspaceaccess"
)

type handlers struct {
	nativeResources                bool
	discoveryStore                 DiscoveryStore
	telemetry                      TelemetryQueries
	runtimeLogsEnabled             bool
	directDeployments              bool
	appQueries                     ApplicationQueries
	appCommands                    ApplicationCommands
	systemArgoQueries              SystemArgoQueries
	systemArgoCommands             SystemArgoCommands
	projectCIQueries               ProjectCIQueries
	projectCICommands              ProjectCICommands
	projectCIAccess                ProjectCIAccess
	projectCIClient                *projectci.ArgoClient
	ciLogReader                    projectci.LogReader
	repositoryBrowser              *repobrowse.Service
	teamInvitees                   TeamInviteeQueries
	deploymentKeys                 DeploymentKeyQueries
	deploymentKeyCommands          DeploymentKeyCommands
	accounts                       *account.Service
	accountDirectory               AccountQueries
	accountCommands                AccountCommands
	publicOrigin                   string
	platformRoles                  PlatformRoleReader
	clock                          Clock
	models                         ModelQueries
	modelCommands                  ModelCommands
	environmentRegistryPrefix      string
	projectCredentialCommands      ProjectCredentialCommands
	credentials                    CredentialQueries
	credentialCommands             CredentialCommands
	environmentBuilds              EnvironmentBuildQueries
	environmentBuildCommands       EnvironmentBuildCommands
	environmentChecks              EnvironmentCheckQueries
	environmentCheckCommands       EnvironmentCheckCommands
	sshKeys                        SSHKeyQueries
	sshKeyCommands                 SSHKeyCommands
	teams                          TeamQueries
	readiness                      Readiness
	commands                       Commands
	projects                       ProjectQueries
	projectCommands                ProjectCommands
	workspaces                     WorkspaceQueries
	workspaceCommands              WorkspaceCommands
	workspaceAccess                *workspaceaccess.Service
	developmentEnvironments        DevelopmentEnvironmentQueries
	developmentEnvironmentCommands DevelopmentEnvironmentCommands
}

type userDTO struct {
	ProtectedUntil   *time.Time `json:"protected_until,omitempty"`
	PlatformVersion  string     `json:"platform_version,omitempty"`
	NativeResources  bool       `json:"native_resources,omitempty"`
	PlatformAdmin    bool       `json:"platform_admin"`
	ID               string     `json:"id"`
	Email            string     `json:"email"`
	DisplayName      string     `json:"display_name"`
	ResourceUsername string     `json:"resource_username"`
	Status           string     `json:"status"`
}

type teamMembershipDTO struct {
	IsDefault    bool        `json:"is_default"`
	Platform     bool        `json:"platform,omitempty"`
	TeamID       string      `json:"team_id"`
	Slug         string      `json:"slug"`
	Name         string      `json:"name"`
	Status       string      `json:"status"`
	MembershipID string      `json:"membership_id"`
	Role         string      `json:"role"`
	Roles        []team.Role `json:"roles"`
}

type workspaceOwnerDTO struct {
	UserID           string      `json:"user_id"`
	MembershipID     string      `json:"membership_id"`
	DisplayName      string      `json:"display_name"`
	ResourceUsername string      `json:"resource_username"`
	Role             string      `json:"role"`
	Roles            []team.Role `json:"roles"`
}

func (h handlers) health(c *gin.Context) {
	writeSuccess(c, http.StatusOK, gin.H{"status": "ok"})
}

func (h handlers) ready(c *gin.Context) {
	if err := h.readiness.Ping(c.Request.Context()); err != nil {
		writeError(c, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "service is unavailable")
		return
	}
	writeSuccess(c, http.StatusOK, gin.H{"status": "ready"})
}

func (h handlers) me(c *gin.Context) {
	user := sessionFrom(c).User
	admin, err := hasActivePlatformAdmin(c.Request.Context(), user.ID, h.platformRoles, h.clock)
	if err != nil {
		writeError(c, 500, "INTERNAL_ERROR", "internal server error")
		return
	}
	version, _ := platformBuild()["version"].(string)
	writeSuccess(c, http.StatusOK, userDTO{
		ProtectedUntil:  sessionFrom(c).Principal.ProtectedUntil,
		PlatformVersion: version,
		NativeResources: h.nativeResources,
		PlatformAdmin:   admin,
		ID:              user.ID.String(), Email: user.Email, DisplayName: user.DisplayName, ResourceUsername: user.ResourceUsername, Status: string(user.Status),
	})
}

func (h handlers) myTeams(c *gin.Context) {
	currentSession := sessionFrom(c)
	contexts, err := h.teams.ListEffectiveMemberships(c.Request.Context(), currentSession.User.ID)
	if err != nil {
		writeError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "internal server error")
		return
	}
	result := make([]teamMembershipDTO, 0, len(contexts))
	preferred := currentSession.User.DefaultMembershipID
	selected := 0
	for i := range contexts {
		membership := contexts[i]
		if currentSession.Principal.ProtectedUntil != nil {
			membership.Membership.Role = team.RoleViewer
		}
		result = append(result, membershipDTO(membership))
		if contexts[i].Membership.CreatedAt.Before(contexts[selected].Membership.CreatedAt) {
			selected = i
		}
	}
	for i := range contexts {
		if preferred != nil && contexts[i].Membership.ID == *preferred {
			selected = i
			break
		}
	}
	if len(result) > 0 {
		result[selected].IsDefault = true
	}
	writeSuccess(c, http.StatusOK, result)
}

func (h handlers) teamContext(c *gin.Context) {
	resolvedScope := scopeFrom(c)
	if resolvedScope.ActiveTeamID == nil || resolvedScope.MembershipID == nil || resolvedScope.MembershipRole == nil {
		writeError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "internal server error")
		return
	}
	context, err := h.teams.ResolveEffectiveMembership(c.Request.Context(), resolvedScope.ActorUserID, *resolvedScope.ActiveTeamID)
	if errors.Is(err, team.ErrAccessDenied) {
		writeError(c, http.StatusForbidden, "TEAM_ACCESS_DENIED", "team access is denied")
		return
	}
	if err != nil {
		writeError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "internal server error")
		return
	}
	if sessionFrom(c).Principal.ProtectedUntil != nil {
		context.Membership.Role = team.RoleViewer
	}
	if context.Membership.ID != *resolvedScope.MembershipID || context.Membership.Role != *resolvedScope.MembershipRole {
		writeError(c, http.StatusForbidden, "TEAM_ACCESS_DENIED", "team access is denied")
		return
	}
	writeSuccess(c, http.StatusOK, membershipDTO(context))
}

func membershipDTO(context team.MembershipContext) teamMembershipDTO {
	return teamMembershipDTO{
		Platform: context.Team.Platform,
		TeamID:   context.Team.ID.String(), Slug: context.Team.Slug, Name: context.Team.Name,
		Status: string(context.Team.Status), MembershipID: context.Membership.ID.String(), Role: string(context.Membership.Role.List()[0]), Roles: context.Membership.Role.List(),
	}
}

func (h handlers) listWorkspaceOwners(c *gin.Context) {
	teamID := scopeFrom(c).ActiveTeamID
	if teamID == nil {
		writeError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "internal server error")
		return
	}
	values, err := h.teams.ListWorkspaceOwners(c.Request.Context(), *teamID)
	if err != nil {
		writeError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "internal server error")
		return
	}
	result := make([]workspaceOwnerDTO, 0, len(values))
	for _, value := range values {
		result = append(result, workspaceOwnerDTO{
			UserID: value.UserID.String(), MembershipID: value.MembershipID.String(), DisplayName: value.DisplayName,
			ResourceUsername: value.ResourceUsername, Role: string(value.Role.List()[0]), Roles: value.Role.List(),
		})
	}
	writeSuccess(c, http.StatusOK, result)
}

type projectDTO struct {
	SourceKind                  project.SourceKind `json:"source_kind"`
	Number                      string             `json:"project_number"`
	Activity                    *project.Activity  `json:"activity,omitempty"`
	ID                          string             `json:"id"`
	TeamID                      string             `json:"team_id"`
	Slug                        string             `json:"slug"`
	Name                        string             `json:"name"`
	Description                 string             `json:"description"`
	RepositoryURL               string             `json:"repository_url"`
	DefaultBranch               string             `json:"default_branch"`
	DefaultEnvironmentVersionID *uuid.UUID         `json:"default_environment_version_id"`
	RepositoryCredentialID      *uuid.UUID         `json:"repository_credential_id"`
	ConfigVersion               int                `json:"config_version"`
	Status                      string             `json:"status"`
	CreatedAt                   time.Time          `json:"created_at"`
	UpdatedAt                   time.Time          `json:"updated_at"`
}

func projectResponse(value project.Project) projectDTO {
	return projectDTO{
		SourceKind: value.SourceKind(),
		Number:     value.Number,
		ID:         value.ID.String(), TeamID: value.TeamID.String(), Slug: value.Slug, Name: value.Name,
		Description: value.Description, RepositoryURL: value.RepositoryURL, DefaultBranch: value.DefaultBranch,
		Status: string(value.Status), CreatedAt: value.CreatedAt, UpdatedAt: value.UpdatedAt,
		DefaultEnvironmentVersionID: value.DefaultEnvironmentVersionID, ConfigVersion: value.ConfigVersion,
		RepositoryCredentialID: value.RepositoryCredentialID,
	}
}

func (h handlers) listProjects(c *gin.Context) {
	resolvedScope := scopeFrom(c)
	if resolvedScope.ActiveTeamID == nil {
		writeError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "internal server error")
		return
	}
	values, err := h.projects.ListProjects(c.Request.Context(), *resolvedScope.ActiveTeamID)
	if err != nil {
		writeError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "internal server error")
		return
	}
	result := make([]projectDTO, 0, len(values))
	activity, err := h.projects.ProjectActivity(c.Request.Context(), *resolvedScope.ActiveTeamID, values)
	if err != nil {
		writeError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "读取项目动态失败")
		return
	}
	for _, value := range values {
		item := projectResponse(value)
		item.Activity = activity[item.ID]
		if item.Activity != nil && item.Activity.RepositoryDefault != "" {
			item.DefaultBranch = item.Activity.RepositoryDefault
		}
		result = append(result, item)
	}
	writeSuccess(c, http.StatusOK, result)
}

type workspaceDTO struct {
	ModelBindingID         *uuid.UUID        `json:"model_binding_id"`
	ID                     string            `json:"id"`
	TeamID                 string            `json:"team_id"`
	ProjectID              string            `json:"project_id"`
	OwnerUserID            string            `json:"owner_user_id"`
	Name                   string            `json:"name"`
	Note                   string            `json:"note"`
	SourceBranch           string            `json:"source_branch"`
	SourceCommit           string            `json:"source_commit"`
	WorkBranch             string            `json:"work_branch"`
	ImageReference         string            `json:"image_reference"`
	EnvironmentVersionID   *uuid.UUID        `json:"environment_version_id"`
	RepositoryCredentialID *uuid.UUID        `json:"repository_credential_id"`
	Status                 string            `json:"status"`
	Runtime                workspace.Runtime `json:"runtime"`
	Health                 workspace.Health  `json:"health"`
	ConnectionsAvailable   bool              `json:"connections_available"`
	IDEAvailable           bool              `json:"ide_available"`
	SSHAvailable           bool              `json:"ssh_available"`
	Version                int               `json:"version"`
	CreatedAt              time.Time         `json:"created_at"`
	UpdatedAt              time.Time         `json:"updated_at"`
}

func workspaceResponse(value workspace.Workspace) workspaceDTO {
	return workspaceDTO{
		ID: value.ID.String(), TeamID: value.TeamID.String(), ProjectID: value.ProjectID.String(), OwnerUserID: value.OwnerUserID.String(),
		Name: value.Name, Note: value.Note, SourceBranch: value.SourceBranch, SourceCommit: value.SourceCommit,
		WorkBranch: value.WorkBranch, ImageReference: value.ImageReference, Status: string(value.Status), Version: value.Version,
		EnvironmentVersionID:   value.EnvironmentVersionID,
		ModelBindingID:         value.ModelBindingID,
		RepositoryCredentialID: value.RepositoryCredentialID,
		Runtime:                value.Runtime,
		Health:                 value.Runtime.CurrentHealth(time.Now().UTC()),
		CreatedAt:              value.CreatedAt, UpdatedAt: value.UpdatedAt,
	}
}

func (h handlers) listWorkspaces(c *gin.Context) {
	teamID := scopeFrom(c).ActiveTeamID
	projectID, err := commandPathID(c.Param("project_id"))
	if err != nil || teamID == nil {
		writeError(c, http.StatusBadRequest, "INVALID_COMMAND", "command is invalid")
		return
	}
	values, err := h.workspaces.ListWorkspaces(c.Request.Context(), *teamID, projectID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		writeError(c, http.StatusNotFound, "PROJECT_NOT_FOUND", "project is not found")
		return
	}
	if err != nil {
		writeError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "internal server error")
		return
	}
	result := make([]workspaceDTO, 0, len(values))
	for _, value := range values {
		dto := workspaceResponse(value)
		if h.workspaceAccess != nil && scopeFrom(c).MembershipRole != nil {
			dto.IDEAvailable = h.workspaceAccess.Available(value, sessionFrom(c).User.ID, *scopeFrom(c).MembershipRole)
			dto.SSHAvailable = h.workspaceAccess.SSHAvailable(value, sessionFrom(c).User.ID, *scopeFrom(c).MembershipRole)
			dto.ConnectionsAvailable = dto.IDEAvailable || dto.SSHAvailable
		}
		result = append(result, dto)
	}
	writeSuccess(c, http.StatusOK, result)
}

type createWorkspaceRequest struct {
	ModelBindingID           *uuid.UUID `json:"model_binding_id"`
	AuthorizeModelCredential bool       `json:"authorize_model_credential"`
	OwnerUserID              *uuid.UUID `json:"owner_user_id"`
	EnvironmentVersionID     *uuid.UUID `json:"environment_version_id"`
	SourceBranch             string     `json:"source_branch"`
	SourceCommit             string     `json:"source_commit"`
	WorkBranch               string     `json:"work_branch"`
	ImageReference           string     `json:"image_reference"`
	Note                     string     `json:"note"`
}

func (h handlers) createWorkspace(c *gin.Context) {
	teamID, err := commandPathID(c.Param("team_id"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "INVALID_COMMAND", "command is invalid")
		return
	}
	projectID, err := commandPathID(c.Param("project_id"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "INVALID_COMMAND", "command is invalid")
		return
	}
	var input createWorkspaceRequest
	if decodeCommand(c, &input) != nil {
		writeError(c, http.StatusBadRequest, "INVALID_COMMAND", "command is invalid")
		return
	}
	op, err := h.workspaceCommands.CreateWorkspace(c.Request.Context(), command.Actor{UserID: sessionFrom(c).User.ID, Scope: scopeFrom(c)}, idempotencyKeyFrom(c), command.CreateWorkspace{
		TeamID: teamID, ProjectID: projectID, OwnerUserID: input.OwnerUserID, SourceBranch: input.SourceBranch, SourceCommit: input.SourceCommit,
		WorkBranch: input.WorkBranch, ImageReference: input.ImageReference, Note: input.Note,
		EnvironmentVersionID: input.EnvironmentVersionID,
		ModelBindingID:       input.ModelBindingID, AuthorizeModelCredential: input.AuthorizeModelCredential,
	})
	if credentialCommandError(c, err) {
		return
	}
	writeSuccess(c, http.StatusOK, operationDTO{OperationID: op.ID.String()})
}

type updateWorkspaceNoteRequest struct {
	ExpectedVersion int    `json:"expected_version"`
	Note            string `json:"note"`
}

func (h handlers) updateWorkspaceNote(c *gin.Context) {
	teamID, err := commandPathID(c.Param("team_id"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "INVALID_COMMAND", "command is invalid")
		return
	}
	projectID, err := commandPathID(c.Param("project_id"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "INVALID_COMMAND", "command is invalid")
		return
	}
	workspaceID, err := commandPathID(c.Param("workspace_id"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "INVALID_COMMAND", "command is invalid")
		return
	}
	var input updateWorkspaceNoteRequest
	if decodeCommand(c, &input) != nil {
		writeError(c, http.StatusBadRequest, "INVALID_COMMAND", "command is invalid")
		return
	}
	op, err := h.workspaceCommands.UpdateWorkspaceNote(c.Request.Context(), command.Actor{UserID: sessionFrom(c).User.ID, Scope: scopeFrom(c)}, idempotencyKeyFrom(c), command.UpdateWorkspaceNote{
		TeamID: teamID, ProjectID: projectID, WorkspaceID: workspaceID, ExpectedVersion: input.ExpectedVersion, Note: input.Note,
	})
	if writeCommandError(c, err) {
		return
	}
	writeSuccess(c, http.StatusOK, operationDTO{OperationID: op.ID.String()})
}

type createProjectRequest struct {
	Slug          string `json:"slug"`
	Name          string `json:"name"`
	Description   string `json:"description"`
	RepositoryURL string `json:"repository_url"`
	DefaultBranch string `json:"default_branch"`
}

func (h handlers) createProject(c *gin.Context) {
	teamID, err := commandPathID(c.Param("team_id"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "INVALID_COMMAND", "command is invalid")
		return
	}
	var input createProjectRequest
	if decodeCommand(c, &input) != nil {
		writeError(c, http.StatusBadRequest, "INVALID_COMMAND", "command is invalid")
		return
	}
	op, err := h.projectCommands.CreateProject(c.Request.Context(), command.Actor{UserID: sessionFrom(c).User.ID, Scope: scopeFrom(c)}, idempotencyKeyFrom(c), command.CreateProject{
		TeamID: teamID, Slug: input.Slug, Name: input.Name, Description: input.Description,
		RepositoryURL: input.RepositoryURL, DefaultBranch: input.DefaultBranch,
	})
	if writeCommandError(c, err) {
		return
	}
	writeSuccess(c, http.StatusOK, operationDTO{OperationID: op.ID.String()})
}

type operationDTO struct {
	OperationID string `json:"operation_id"`
}

type grantMembershipRequest struct {
	Roles           []team.Role `json:"roles"`
	MembershipID    *uuid.UUID  `json:"membership_id"`
	ExpectedVersion int         `json:"expected_version"`
	UserID          uuid.UUID   `json:"user_id"`
	Role            team.Role   `json:"role"`
	EffectiveAt     *time.Time  `json:"effective_at"`
	ExpiresAt       *time.Time  `json:"expires_at"`
}

type revokeMembershipRequest struct {
	ExpectedVersion int `json:"expected_version"`
}

func (h handlers) createTeam(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	var input command.CreateTeam
	if decodeCommand(c, &input) != nil {
		writeError(c, http.StatusBadRequest, "INVALID_COMMAND", "command is invalid")
		return
	}
	op, err := h.commands.CreateTeam(c.Request.Context(), command.Actor{UserID: sessionFrom(c).User.ID, Scope: scopeFrom(c)}, idempotencyKeyFrom(c), input)
	if writeCommandError(c, err) {
		return
	}
	writeSuccess(c, http.StatusOK, operationDTO{OperationID: op.ID.String()})
}

func (h handlers) grantMembership(c *gin.Context) {
	teamID, err := commandPathID(c.Param("team_id"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "INVALID_COMMAND", "command is invalid")
		return
	}
	var input grantMembershipRequest
	if decodeCommand(c, &input) != nil {
		writeError(c, http.StatusBadRequest, "INVALID_COMMAND", "command is invalid")
		return
	}
	if input.Roles != nil {
		if input.Role != "" {
			writeError(c, 400, "INVALID_COMMAND", "specify roles only")
			return
		}
		input.Role = team.Roles(input.Roles...)
	} else {
		input.Role = team.Roles(input.Role)
	}
	if !input.Role.Valid() {
		writeError(c, 400, "INVALID_COMMAND", "invalid team roles")
		return
	}
	var effectiveAt time.Time
	if input.EffectiveAt != nil {
		effectiveAt = *input.EffectiveAt
	}
	op, err := h.commands.GrantMembership(c.Request.Context(), command.Actor{UserID: sessionFrom(c).User.ID, Scope: scopeFrom(c)}, idempotencyKeyFrom(c), command.GrantMembership{
		TeamID: teamID, UserID: input.UserID, Role: input.Role, MembershipID: input.MembershipID, ExpectedVersion: input.ExpectedVersion, EffectiveAt: effectiveAt, ExpiresAt: input.ExpiresAt,
	})
	if writeCommandError(c, err) {
		return
	}
	writeSuccess(c, http.StatusOK, operationDTO{OperationID: op.ID.String()})
}

func (h handlers) revokeMembership(c *gin.Context) {
	teamID, err := commandPathID(c.Param("team_id"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "INVALID_COMMAND", "command is invalid")
		return
	}
	membershipID, err := commandPathID(c.Param("membership_id"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "INVALID_COMMAND", "command is invalid")
		return
	}
	var input revokeMembershipRequest
	if decodeCommand(c, &input) != nil {
		writeError(c, http.StatusBadRequest, "INVALID_COMMAND", "command is invalid")
		return
	}
	op, err := h.commands.RevokeMembership(c.Request.Context(), command.Actor{UserID: sessionFrom(c).User.ID, Scope: scopeFrom(c)}, idempotencyKeyFrom(c), command.RevokeMembership{
		TeamID: teamID, MembershipID: membershipID, ExpectedVersion: input.ExpectedVersion,
	})
	if writeCommandError(c, err) {
		return
	}
	writeSuccess(c, http.StatusOK, operationDTO{OperationID: op.ID.String()})
}

func decodeCommand(c *gin.Context, value any) error {
	decoder := json.NewDecoder(c.Request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(value); err != nil {
		return err
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		if err == nil {
			return errors.New("multiple JSON documents")
		}
		return err
	}
	return nil
}

func commandPathID(raw string) (uuid.UUID, error) {
	value, err := uuid.Parse(raw)
	if err != nil || value == uuid.Nil || value.String() != raw {
		return uuid.Nil, errors.New("invalid path UUID")
	}
	return value, nil
}

func writeCommandError(c *gin.Context, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, command.ErrIdempotencyKeyRequired):
		writeError(c, http.StatusBadRequest, "IDEMPOTENCY_KEY_REQUIRED", "idempotency key is required")
	case errors.Is(err, command.ErrInvalidCommand):
		writeError(c, http.StatusBadRequest, "INVALID_COMMAND", "command is invalid")
	case errors.Is(err, command.ErrDevelopmentEnvironmentNotFound):
		writeError(c, http.StatusNotFound, command.CodeDevelopmentEnvironmentNotFound, "development environment is not found")
	case errors.Is(err, command.ErrDevelopmentEnvironmentVersionNotFound):
		writeError(c, http.StatusNotFound, command.CodeDevelopmentEnvironmentVersionNotFound, "development environment version is not found")
	case errors.Is(err, command.ErrDevelopmentEnvironmentOwnerRequired):
		writeError(c, http.StatusForbidden, command.CodeDevelopmentEnvironmentOwnerRequired, "development environment owner or admin is required")
	case errors.Is(err, persistence.ErrDevelopmentEnvironmentSlugExists):
		writeError(c, http.StatusConflict, command.CodeDevelopmentEnvironmentSlugExists, "development environment slug already exists")
	case errors.Is(err, persistence.ErrDevelopmentEnvironmentVersionExists):
		writeError(c, http.StatusConflict, command.CodeDevelopmentEnvironmentVersionExists, "development environment version already exists")
	case errors.Is(err, authorization.ErrPlatformRoleRequired):
		writeError(c, http.StatusForbidden, "PLATFORM_ROLE_REQUIRED", "platform admin role is required")
	case errors.Is(err, authorization.ErrTeamAdminRequired):
		writeError(c, http.StatusForbidden, "TEAM_ADMIN_REQUIRED", "team admin membership is required")
	case errors.Is(err, authorization.ErrTeamDeveloperRequired):
		writeError(c, http.StatusForbidden, "TEAM_DEVELOPER_REQUIRED", "team developer membership is required")
	case errors.Is(err, identity.ErrUserNotFound):
		writeError(c, http.StatusNotFound, "USER_NOT_FOUND", "target user is not found")
	case errors.Is(err, command.ErrUserInactive):
		writeError(c, http.StatusForbidden, "USER_INACTIVE", "target user is inactive")
	case errors.Is(err, command.ErrTeamNotFound):
		writeError(c, http.StatusNotFound, "TEAM_NOT_FOUND", "target team is not found")
	case errors.Is(err, command.ErrTeamSlugAlreadyExists):
		writeError(c, http.StatusConflict, "TEAM_SLUG_ALREADY_EXISTS", "team slug already exists")
	case errors.Is(err, project.ErrTotalLimit), errors.Is(err, project.ErrDailyLimit), errors.Is(err, project.ErrMonthlyLimit), errors.Is(err, project.ErrYearLimit):
		writeError(c, http.StatusConflict, "PROJECT_LIMIT_REACHED", err.Error())
	case errors.Is(err, command.ErrProjectSlugAlreadyExists):
		writeError(c, http.StatusConflict, "PROJECT_SLUG_ALREADY_EXISTS", "project slug already exists")
	case errors.Is(err, command.ErrProjectNotFound):
		writeError(c, http.StatusNotFound, command.CodeProjectNotFound, "project is not found")
	case errors.Is(err, command.ErrProjectDefaultEnvironmentRequired):
		writeError(c, http.StatusBadRequest, command.CodeProjectDefaultEnvironmentRequired, "select an environment version or configure the project default")
	case errors.Is(err, command.ErrProjectRepositoryAlreadyExists):
		writeError(c, http.StatusConflict, "PROJECT_REPOSITORY_ALREADY_EXISTS", "repository is already registered in this team")
	case errors.Is(err, command.ErrWorkspaceBranchAlreadyActive):
		writeError(c, http.StatusConflict, "WORKSPACE_BRANCH_ALREADY_ACTIVE", "work branch is already used by an active workspace")
	case errors.Is(err, command.ErrWorkspaceNotFound):
		writeError(c, http.StatusNotFound, "WORKSPACE_NOT_FOUND", "workspace or project is not found")
	case errors.Is(err, command.ErrWorkspaceOwnerNotEligible):
		writeError(c, http.StatusForbidden, command.CodeWorkspaceOwnerNotEligible, "workspace owner must be an active developer or admin in the team")
	case errors.Is(err, command.ErrWorkspaceOwnerRequired):
		writeError(c, http.StatusForbidden, "WORKSPACE_OWNER_REQUIRED", "workspace owner or admin is required")
	case errors.Is(err, command.ErrWorkspaceStateConflict):
		writeError(c, http.StatusConflict, "WORKSPACE_STATE_CONFLICT", "workspace state does not allow this action")
	case errors.Is(err, command.ErrMembershipAlreadyActive):
		writeError(c, http.StatusConflict, "MEMBERSHIP_ALREADY_ACTIVE", "membership is already active")
	case errors.Is(err, command.ErrMembershipNotActive):
		writeError(c, http.StatusConflict, "MEMBERSHIP_NOT_ACTIVE", "membership is not active")
	case errors.Is(err, command.ErrIdempotencyConflict):
		writeError(c, http.StatusConflict, "OPERATION_IDEMPOTENCY_CONFLICT", "idempotency key conflicts with an existing operation")
	case errors.Is(err, command.ErrConcurrentModification):
		writeError(c, http.StatusConflict, "CONCURRENT_MODIFICATION", "command conflicts with current state")
	default:
		writeError(c, http.StatusInternalServerError, "INTERNAL_ERROR", "internal server error")
	}
	return true
}
