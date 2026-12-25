package persistence

import (
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"rock/internal/controlplane/identity"
)

type userRow struct {
	DefaultMembershipID *uuid.UUID `gorm:"type:char(36)"`
	ID                  string     `gorm:"type:char(36);primaryKey"`
	Email               string     `gorm:"type:varchar(320);not null;uniqueIndex:uk_users_email"`
	DisplayName         string     `gorm:"type:varchar(200);not null"`
	ResourceUsername    string     `gorm:"type:varchar(32);not null;default:'';uniqueIndex:uk_users_resource_username"`
	Status              string     `gorm:"type:varchar(20);not null;index;check:chk_users_status,status IN ('active','suspended','disabled')"`
	ProfileVersion      int        `gorm:"not null;default:1;check:chk_users_profile_version,profile_version > 0"`
	CreatedAt           time.Time  `gorm:"not null"`
	UpdatedAt           time.Time  `gorm:"not null"`
}

func (userRow) TableName() string { return "users" }

func (row *userRow) BeforeCreate(*gorm.DB) error {
	if row.ResourceUsername == "" {
		id, err := uuid.Parse(row.ID)
		if err != nil {
			return err
		}
		row.ResourceUsername = identity.ResourceUsernameForID(id)
	}
	return nil
}

type teamRow struct {
	PlatformMarker *bool     `gorm:"uniqueIndex:uk_platform_team"`
	ID             string    `gorm:"type:char(36);primaryKey"`
	Slug           string    `gorm:"type:varchar(63);not null;uniqueIndex:uk_teams_slug"`
	Name           string    `gorm:"type:varchar(200);not null"`
	Note           string    `gorm:"type:varchar(500);not null;default:''"`
	DeletedAt      *time.Time
	Status         string    `gorm:"type:varchar(20);not null;index;check:chk_teams_status,status IN ('active','suspended','disabled')"`
	ConfigVersion  int       `gorm:"not null;default:1;check:chk_teams_config_version,config_version > 0"`
	CreatedAt      time.Time `gorm:"not null"`
	UpdatedAt      time.Time `gorm:"not null"`
}

func (teamRow) TableName() string { return "teams" }

type projectRow struct {
	ProjectNumber               string                           `gorm:"type:char(6)"`
	ID                          string                           `gorm:"type:char(36);primaryKey"`
	TeamID                      string                           `gorm:"type:char(36);not null;uniqueIndex:uk_projects_team_slug,priority:1;uniqueIndex:uk_projects_team_repository,priority:1;index:idx_projects_team_created,priority:1"`
	Slug                        string                           `gorm:"type:varchar(63);not null;uniqueIndex:uk_projects_team_slug,priority:2"`
	Name                        string                           `gorm:"type:varchar(200);not null"`
	Description                 string                           `gorm:"type:varchar(500);not null"`
	RepositoryURL               string                           `gorm:"type:varchar(2048);not null"`
	RepositoryHash              []byte                           `gorm:"type:binary(32);not null;uniqueIndex:uk_projects_team_repository,priority:2"`
	DefaultBranch               string                           `gorm:"type:varchar(255);not null"`
	RepositoryCredentialID      *string                          `gorm:"type:char(36);index"`
	RepositoryCredential        *credentialRow                   `gorm:"foreignKey:RepositoryCredentialID;references:ID;constraint:OnUpdate:RESTRICT,OnDelete:RESTRICT"`
	DefaultEnvironmentVersionID *string                          `gorm:"type:char(36);index"`
	DefaultEnvironmentVersion   developmentEnvironmentVersionRow `gorm:"foreignKey:DefaultEnvironmentVersionID;references:ID;constraint:OnUpdate:RESTRICT,OnDelete:RESTRICT"`
	ConfigVersion               int                              `gorm:"not null;default:1;check:chk_projects_config_version,config_version > 0"`
	Status                      string                           `gorm:"type:varchar(20);not null;check:chk_projects_status,status = 'active'"`
	CreatedAt                   time.Time                        `gorm:"not null;index:idx_projects_team_created,priority:2"`
	UpdatedAt                   time.Time                        `gorm:"not null"`
	Team                        teamRow                          `gorm:"foreignKey:TeamID;references:ID;constraint:OnUpdate:RESTRICT,OnDelete:RESTRICT"`
}

func (projectRow) TableName() string { return "projects" }

type workspaceRow struct {
	ID                     string                           `gorm:"type:char(36);primaryKey"`
	TeamID                 string                           `gorm:"type:char(36);not null;index:idx_workspaces_team_project_created,priority:1"`
	ProjectID              string                           `gorm:"type:char(36);not null;index:idx_workspaces_team_project_created,priority:2"`
	OwnerUserID            string                           `gorm:"type:char(36);not null;index:idx_workspaces_owner_created,priority:1"`
	Name                   string                           `gorm:"type:varchar(63);not null;uniqueIndex:uk_workspaces_name"`
	Note                   string                           `gorm:"type:varchar(500);not null;default:''"`
	SourceBranch           string                           `gorm:"type:varchar(255);not null"`
	SourceCommit           string                           `gorm:"type:varchar(64);not null"`
	WorkBranch             string                           `gorm:"type:varchar(255);not null"`
	ImageReference         string                           `gorm:"type:varchar(2048);not null"`
	EnvironmentVersionID   *string                          `gorm:"type:char(36)"`
	ModelBindingID         *string                          `gorm:"type:char(36)"`
	ModelBinding           *modelBindingRow                 `gorm:"foreignKey:ModelBindingID;references:ID;constraint:OnUpdate:RESTRICT,OnDelete:RESTRICT"`
	RepositoryCredentialID *string                          `gorm:"type:char(36);index"`
	RepositoryCredential   *credentialRow                   `gorm:"foreignKey:RepositoryCredentialID;references:ID;constraint:OnUpdate:RESTRICT,OnDelete:RESTRICT"`
	EnvironmentVersion     developmentEnvironmentVersionRow `gorm:"foreignKey:EnvironmentVersionID;references:ID;constraint:OnUpdate:RESTRICT,OnDelete:RESTRICT"`
	RuntimeDetails         []byte                           `gorm:"type:json;not null;default:'{}'"`
	Status                 string                           `gorm:"type:varchar(20);not null;index;check:chk_workspaces_status,status IN ('requested','provisioning','ready','pausing','resuming','recycling','paused','recycled','failed')"`
	Version                int                              `gorm:"not null;default:1;check:chk_workspaces_version,version > 0"`
	CreatedAt              time.Time                        `gorm:"not null;index:idx_workspaces_team_project_created,priority:3;index:idx_workspaces_owner_created,priority:2"`
	UpdatedAt              time.Time                        `gorm:"not null"`
	Team                   teamRow                          `gorm:"foreignKey:TeamID;references:ID;constraint:OnUpdate:RESTRICT,OnDelete:RESTRICT"`
	Project                projectRow                       `gorm:"foreignKey:ProjectID;references:ID;constraint:OnUpdate:RESTRICT,OnDelete:RESTRICT"`
	Owner                  userRow                          `gorm:"foreignKey:OwnerUserID;references:ID;constraint:OnUpdate:RESTRICT,OnDelete:RESTRICT"`
}

func (workspaceRow) TableName() string { return "workspaces" }

type membershipRow struct {
	ID          string     `gorm:"type:char(36);primaryKey"`
	TeamID      string     `gorm:"type:char(36);not null;index:idx_memberships_team_status,priority:1"`
	UserID      string     `gorm:"type:char(36);not null;index:idx_memberships_user_status,priority:1"`
	Role        string     `gorm:"type:varchar(40);not null;check:chk_memberships_role,role IN ('viewer','developer','admin','release_manager','admin,developer','admin,release_manager','developer,release_manager','admin,developer,release_manager')"`
	Status      string     `gorm:"type:varchar(20);not null;index:idx_memberships_team_status,priority:2;index:idx_memberships_user_status,priority:2;check:chk_memberships_status,status IN ('active','revoked','expired')"`
	EffectiveAt time.Time  `gorm:"not null;index:idx_memberships_user_status,priority:3"`
	ExpiresAt   *time.Time `gorm:"index:idx_memberships_user_status,priority:4;check:chk_memberships_expiry,expires_at IS NULL OR expires_at > effective_at"`
	Source      string     `gorm:"type:varchar(100);not null"`
	Version     int        `gorm:"not null;default:1;check:chk_memberships_version,version > 0"`
	CreatedAt   time.Time  `gorm:"not null"`
	UpdatedAt   time.Time  `gorm:"not null"`
	Team        teamRow    `gorm:"foreignKey:TeamID;references:ID;constraint:OnUpdate:RESTRICT,OnDelete:RESTRICT"`
	User        userRow    `gorm:"foreignKey:UserID;references:ID;constraint:OnUpdate:RESTRICT,OnDelete:RESTRICT"`
}

func (membershipRow) TableName() string { return "team_memberships" }

type platformRoleBindingRow struct {
	ID             string     `gorm:"type:char(36);primaryKey"`
	UserID         string     `gorm:"type:char(36);not null;index:idx_platform_roles_user_status,priority:1"`
	Role           string     `gorm:"type:varchar(30);not null;check:chk_platform_roles_role,role IN ('platform_admin','asset_operator','auditor')"`
	Scope          string     `gorm:"type:varchar(20);not null;check:chk_platform_roles_scope,scope = 'platform'"`
	EffectiveAt    time.Time  `gorm:"not null"`
	ExpiresAt      *time.Time `gorm:"check:chk_platform_roles_expiry,expires_at IS NULL OR expires_at > effective_at"`
	GrantReference string     `gorm:"type:varchar(255);not null"`
	Status         string     `gorm:"type:varchar(20);not null;index:idx_platform_roles_user_status,priority:2;check:chk_platform_roles_status,status IN ('active','revoked','expired')"`
	Version        int        `gorm:"not null;default:1;check:chk_platform_roles_version,version > 0"`
	CreatedAt      time.Time  `gorm:"not null"`
	UpdatedAt      time.Time  `gorm:"not null"`
	User           userRow    `gorm:"foreignKey:UserID;references:ID;constraint:OnUpdate:RESTRICT,OnDelete:RESTRICT"`
}

func (platformRoleBindingRow) TableName() string { return "platform_role_bindings" }

type operationRow struct {
	ID             string    `gorm:"type:char(36);primaryKey"`
	Type           string    `gorm:"type:varchar(40);not null;index:idx_operations_type_status,priority:1;check:chk_operations_type,type IN ('promotion.approval','deployment.verify','deployment.request','binding.configure','release.create','application.save','artifact.verify','system.argo.configure','project.ci.configure','project.ci.run','project.ci.cancel','deployment_key.create','deployment_key.revoke','user.create','model_provider.create','model_binding.create','model_binding.check','credential.register','credential.revoke','development_environment.version.build','development_environment.version.check','ssh_key.register','ssh_key.revoke','team.create','membership.grant','membership.revoke','project.create','project.repository_credential.update','project.default_environment.update','workspace.create','workspace.note.update','workspace.provision.retry','workspace.pause','workspace.resume','workspace.recycle','development_environment.create','development_environment.version.create')"`
	Status         string    `gorm:"type:varchar(20);not null;index:idx_operations_type_status,priority:2;check:chk_operations_status,status IN ('pending','succeeded','failed')"`
	ActorUserID    string    `gorm:"type:char(36);not null;uniqueIndex:uk_operations_actor_key,priority:1"`
	ScopeType      string    `gorm:"type:varchar(20);not null;check:chk_operations_scope,scope_type IN ('platform','team')"`
	TeamID         *string   `gorm:"type:char(36)"`
	TargetUserID   *string   `gorm:"type:char(36)"`
	RequestID      string    `gorm:"type:varchar(255);not null"`
	IdempotencyKey string    `gorm:"type:varchar(255);not null;uniqueIndex:uk_operations_actor_key,priority:2"`
	CommandHash    []byte    `gorm:"type:binary(32);not null"`
	CommandPayload []byte    `gorm:"type:json;not null"`
	ErrorCode      string    `gorm:"type:varchar(100)"`
	CreatedAt      time.Time `gorm:"not null;index:idx_operations_created_status,priority:1"`
	UpdatedAt      time.Time `gorm:"not null;index:idx_operations_created_status,priority:2"`
	Actor          userRow   `gorm:"foreignKey:ActorUserID;references:ID;constraint:OnUpdate:RESTRICT,OnDelete:RESTRICT"`
	Team           teamRow   `gorm:"foreignKey:TeamID;references:ID;constraint:OnUpdate:RESTRICT,OnDelete:RESTRICT"`
	TargetUser     userRow   `gorm:"foreignKey:TargetUserID;references:ID;constraint:OnUpdate:RESTRICT,OnDelete:RESTRICT"`
}

func (operationRow) TableName() string { return "operations" }

type outboxRow struct {
	ID            string  `gorm:"type:char(36);primaryKey"`
	OperationID   string  `gorm:"type:char(36);not null;uniqueIndex:uk_outbox_operation_event,priority:1;index:idx_outbox_status_available,priority:1"`
	EventType     string  `gorm:"type:varchar(40);not null;uniqueIndex:uk_outbox_operation_event,priority:2;check:chk_outbox_event_type,event_type IN ('deployment.requested','artifact.discovered','system.argo.configured','project.ci.configured','project.ci.requested','project.ci.cancel_requested','deployment_key.created','deployment_key.revoked','user.created','model_provider.created','model_binding.created','model_check.requested','credential.registered','credential.revoked','environment_build.requested','environment_check.requested','ssh_key.registered','ssh_key.revoked','team.created','membership.granted','membership.revoked','project.created','project.repository_credential_updated','project.default_environment_updated','workspace.requested','workspace.pause_requested','workspace.resume_requested','workspace.recycle_requested','workspace.note_updated','development_environment.created','development_environment.version_created')"`
	AggregateType string  `gorm:"type:varchar(20);not null;check:chk_outbox_aggregate_type,aggregate_type IN ('deployment','system_config','project_ci','deployment_key','user','model_provider','model_binding','model_check','credential','environment_build','environment_check','ssh_key','team','membership','project','workspace','dev_environment','dev_env_version')"`
	AggregateID   string  `gorm:"type:char(36);not null"`
	Payload       []byte  `gorm:"type:json;not null"`
	Status        string  `gorm:"type:varchar(20);not null;index:idx_outbox_status_available,priority:2;check:chk_outbox_status,status IN ('pending','processing','published','failed')"`
	Attempts      int     `gorm:"not null;default:0;check:chk_outbox_attempts,attempts >= 0"`
	LeaseToken    *string `gorm:"type:char(36)"`
	LeaseUntil    *time.Time
	AvailableAt   time.Time    `gorm:"not null;index:idx_outbox_status_available,priority:3"`
	LastError     string       `gorm:"type:varchar(1000)"`
	CreatedAt     time.Time    `gorm:"not null"`
	UpdatedAt     time.Time    `gorm:"not null"`
	Operation     operationRow `gorm:"foreignKey:OperationID;references:ID;constraint:OnUpdate:RESTRICT,OnDelete:RESTRICT"`
}

func (outboxRow) TableName() string { return "outbox_messages" }
