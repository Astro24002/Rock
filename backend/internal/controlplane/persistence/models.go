package persistence

import "time"

type userRow struct {
	ID             string    `gorm:"type:char(36);primaryKey"`
	Email          string    `gorm:"type:varchar(320);not null;uniqueIndex:uk_users_email"`
	DisplayName    string    `gorm:"type:varchar(200);not null"`
	Status         string    `gorm:"type:varchar(20);not null;index;check:chk_users_status,status IN ('active','suspended','disabled')"`
	ProfileVersion int       `gorm:"not null;default:1;check:chk_users_profile_version,profile_version > 0"`
	CreatedAt      time.Time `gorm:"not null"`
	UpdatedAt      time.Time `gorm:"not null"`
}

func (userRow) TableName() string { return "users" }

type teamRow struct {
	ID            string    `gorm:"type:char(36);primaryKey"`
	Slug          string    `gorm:"type:varchar(63);not null;uniqueIndex:uk_teams_slug"`
	Name          string    `gorm:"type:varchar(200);not null"`
	Status        string    `gorm:"type:varchar(20);not null;index;check:chk_teams_status,status IN ('active','suspended','disabled')"`
	ConfigVersion int       `gorm:"not null;default:1;check:chk_teams_config_version,config_version > 0"`
	CreatedAt     time.Time `gorm:"not null"`
	UpdatedAt     time.Time `gorm:"not null"`
}

func (teamRow) TableName() string { return "teams" }

type membershipRow struct {
	ID          string     `gorm:"type:char(36);primaryKey"`
	TeamID      string     `gorm:"type:char(36);not null;index:idx_memberships_team_status,priority:1"`
	UserID      string     `gorm:"type:char(36);not null;index:idx_memberships_user_status,priority:1"`
	Role        string     `gorm:"type:varchar(20);not null;check:chk_memberships_role,role IN ('viewer','developer','admin')"`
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
	Type           string    `gorm:"type:varchar(40);not null;index:idx_operations_type_status,priority:1;check:chk_operations_type,type IN ('team.create','membership.grant','membership.revoke')"`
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
	ID            string       `gorm:"type:char(36);primaryKey"`
	OperationID   string       `gorm:"type:char(36);not null;uniqueIndex:uk_outbox_operation_event,priority:1;index:idx_outbox_status_available,priority:1"`
	EventType     string       `gorm:"type:varchar(40);not null;uniqueIndex:uk_outbox_operation_event,priority:2;check:chk_outbox_event_type,event_type IN ('team.created','membership.granted','membership.revoked')"`
	AggregateType string       `gorm:"type:varchar(20);not null;check:chk_outbox_aggregate_type,aggregate_type IN ('team','membership')"`
	AggregateID   string       `gorm:"type:char(36);not null"`
	Payload       []byte       `gorm:"type:json;not null"`
	Status        string       `gorm:"type:varchar(20);not null;index:idx_outbox_status_available,priority:2;check:chk_outbox_status,status IN ('pending','processing','published','failed')"`
	Attempts      int          `gorm:"not null;default:0;check:chk_outbox_attempts,attempts >= 0"`
	AvailableAt   time.Time    `gorm:"not null;index:idx_outbox_status_available,priority:3"`
	LastError     string       `gorm:"type:varchar(1000)"`
	CreatedAt     time.Time    `gorm:"not null"`
	UpdatedAt     time.Time    `gorm:"not null"`
	Operation     operationRow `gorm:"foreignKey:OperationID;references:ID;constraint:OnUpdate:RESTRICT,OnDelete:RESTRICT"`
}

func (outboxRow) TableName() string { return "outbox_messages" }
