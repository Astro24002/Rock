package team

import (
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
)

var (
	ErrAccessDenied         = errors.New("team access denied")
	ErrPlatformRoleRequired = errors.New("platform role required")
)

const PlatformName = "平台管理"
const PlatformSlug = "platform-management"

func Reserved(slug, name string) bool {
	return slug == PlatformSlug || slug == "default" || name == PlatformName || name == "默认团队"
}

func ValidProfile(name, note string) bool {
	if name == "" || utf8.RuneCountInString(name) > 32 || utf8.RuneCountInString(note) > 500 {
		return false
	}
	for _, r := range name {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' {
			return false
		}
	}
	return true
}

type TeamStatus string

const (
	TeamStatusActive    TeamStatus = "active"
	TeamStatusSuspended TeamStatus = "suspended"
	TeamStatusDisabled  TeamStatus = "disabled"
)

type MembershipStatus string

const (
	MembershipStatusActive  MembershipStatus = "active"
	MembershipStatusRevoked MembershipStatus = "revoked"
	MembershipStatusExpired MembershipStatus = "expired"
)

type BindingStatus string

const (
	BindingStatusActive  BindingStatus = "active"
	BindingStatusRevoked BindingStatus = "revoked"
	BindingStatusExpired BindingStatus = "expired"
)

type Role string

const (
	RoleViewer    Role = "viewer"
	RoleDeveloper Role = "developer"
	RoleAdmin     Role = "admin"
	RoleRelease   Role = "release_manager"
)

// A canonical order preserves membership identity and stable grant hashes.
func Roles(values ...Role) Role {
	seen := map[Role]bool{}
	for _, v := range values {
		switch v {
		case RoleAdmin, RoleDeveloper, RoleRelease, RoleViewer:
		default:
			return ""
		}
		seen[v] = true
	}
	// All other roles include viewer rights; keep schema 58's canonical sets.
	if len(seen) > 1 {
		delete(seen, RoleViewer)
	}
	var parts []string
	for _, v := range []Role{RoleAdmin, RoleDeveloper, RoleRelease, RoleViewer} {
		if seen[v] {
			parts = append(parts, string(v))
		}
	}
	return Role(strings.Join(parts, ","))
}
func (r Role) List() []Role {
	var values []Role
	for _, v := range strings.Split(string(r), ",") {
		values = append(values, Role(v))
	}
	return values
}
func (r Role) Valid() bool { return r != "" && Roles(r.List()...) == r }
func (r Role) Has(v Role) bool {
	if !r.Valid() {
		return false
	}
	for _, item := range r.List() {
		if item == v {
			return true
		}
	}
	return false
}
func (r Role) CanDevelop() bool { return r.Has(RoleAdmin) || r.Has(RoleDeveloper) }
func (r Role) CanDeliver() bool { return r.CanDevelop() || r.Has(RoleRelease) }
func (r Role) Privileged() bool { return r.Has(RoleAdmin) || r.Has(RoleRelease) }
func (r Role) CanDeploy(level string) bool {
	switch level {
	case "normal":
		return r.CanDeliver()
	case "protected":
		return r.Has(RoleRelease)
	}
	return false
}

type PlatformRole string

const (
	PlatformRoleAdmin         PlatformRole = "platform_admin"
	PlatformRoleAssetOperator PlatformRole = "asset_operator"
	PlatformRoleAuditor       PlatformRole = "auditor"
)

func (r PlatformRole) Valid() bool {
	switch r {
	case PlatformRoleAdmin, PlatformRoleAssetOperator, PlatformRoleAuditor:
		return true
	default:
		return false
	}
}

type PlatformScope string

const PlatformScopePlatform PlatformScope = "platform"

func (s PlatformScope) Valid() bool { return s == PlatformScopePlatform }

type Team struct {
	Platform      bool
	ID            uuid.UUID
	Slug          string
	Name          string
	Note          string
	Status        TeamStatus
	ConfigVersion int
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

type Membership struct {
	ID          uuid.UUID
	TeamID      uuid.UUID
	UserID      uuid.UUID
	Role        Role
	Status      MembershipStatus
	EffectiveAt time.Time
	ExpiresAt   *time.Time
	Source      string
	Version     int
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

func (m Membership) EffectiveAtTime(now time.Time) bool {
	return m.Status == MembershipStatusActive &&
		!now.Before(m.EffectiveAt) &&
		(m.ExpiresAt == nil || now.Before(*m.ExpiresAt))
}

type MembershipContext struct {
	Team       Team
	Membership Membership
}

type WorkspaceOwner struct {
	UserID           uuid.UUID
	MembershipID     uuid.UUID
	DisplayName      string
	ResourceUsername string
	Role             Role
}

type PlatformRoleBinding struct {
	ID             uuid.UUID
	UserID         uuid.UUID
	Role           PlatformRole
	Scope          PlatformScope
	EffectiveAt    time.Time
	ExpiresAt      *time.Time
	GrantReference string
	Status         BindingStatus
	Version        int
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

func (b PlatformRoleBinding) EffectiveAtTime(now time.Time) bool {
	return b.Status == BindingStatusActive && b.Role == PlatformRoleAdmin && b.Scope == PlatformScopePlatform &&
		!now.Before(b.EffectiveAt) && (b.ExpiresAt == nil || now.Before(*b.ExpiresAt))
}
