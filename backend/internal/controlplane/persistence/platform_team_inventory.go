package persistence

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/team"
)

// LegacyPlatformTeamInventory describes the pre-migration state, not a grant or
// a migration decision. Zero effective platform admins blocks cutover even when
// there is no marked team (TeamID == uuid.Nil).
type LegacyPlatformTeamInventory struct {
	TeamID                  uuid.UUID
	TeamStatus              team.TeamStatus
	ConfigVersion           int
	EffectivePlatformAdmins int
	Memberships             []LegacyPlatformMembership
	DefaultReferences       []LegacyPlatformDefault
	BusinessReferences      map[string]int64
}

type LegacyMembershipOrigin string

const (
	LegacySynthetic LegacyMembershipOrigin = "synthetic"
	LegacyExplicit  LegacyMembershipOrigin = "explicit"
	LegacyUnknown   LegacyMembershipOrigin = "unknown"
)

type LegacyPlatformMembership struct {
	ID, UserID    uuid.UUID
	Role          team.Role
	Status        team.MembershipStatus
	Current       bool // Membership status and time window only, not authorization.
	PlatformAdmin bool
	Origin        LegacyMembershipOrigin
}

type LegacyPlatformDefault struct {
	UserID, MembershipID uuid.UUID
}

type PlatformTeamDisposition string

const (
	PlatformTeamBlocked PlatformTeamDisposition = "blocked"
	PlatformTeamAbsent  PlatformTeamDisposition = "absent"
	PlatformTeamRetired PlatformTeamDisposition = "retired"
	PlatformTeamRetire  PlatformTeamDisposition = "retire"
	PlatformTeamKeep    PlatformTeamDisposition = "keep_business_team"
)

// Review is a dry run, never an authorization to mutate the scanned rows.
// A write path must repeat the checks against locked, current data.
func (report LegacyPlatformTeamInventory) Review() (PlatformTeamDisposition, []string) {
	var blockers []string
	if report.EffectivePlatformAdmins == 0 {
		blockers = append(blockers, "no_effective_platform_admin")
	}
	keep := len(report.BusinessReferences) > 0
	retired := report.TeamStatus == team.TeamStatusDisabled && len(report.DefaultReferences) == 0
	members := make(map[uuid.UUID]uuid.UUID, len(report.Memberships))
	for _, m := range report.Memberships {
		members[m.ID] = m.UserID
		switch m.Origin {
		case LegacySynthetic:
			if m.Status == team.MembershipStatusActive {
				retired = false
			}
			if m.Role != team.RoleAdmin {
				blockers = append(blockers, "unexpected_synthetic_role:"+m.ID.String())
			}
		case LegacyExplicit:
			keep = true
			// Removing the marker must not silently activate a previously hidden grant.
			if !m.Role.Valid() || (m.Status == team.MembershipStatusActive && !m.PlatformAdmin) {
				blockers = append(blockers, "review_explicit_grant:"+m.ID.String())
			}
		default:
			blockers = append(blockers, "unknown_membership_origin:"+m.ID.String())
		}
	}
	for _, pref := range report.DefaultReferences {
		if owner, ok := members[pref.MembershipID]; !ok || owner != pref.UserID {
			blockers = append(blockers, "default_owner_mismatch:"+pref.UserID.String())
		}
	}
	if len(blockers) > 0 {
		return PlatformTeamBlocked, blockers
	}
	if report.TeamID == uuid.Nil {
		return PlatformTeamAbsent, nil
	}
	if keep {
		return PlatformTeamKeep, nil
	}
	if retired {
		return PlatformTeamRetired, nil
	}
	return PlatformTeamRetire, nil
}

// InventoryLegacyPlatformTeam reads schema 58 without bootstrapping or repairing it.
func (r *Repository) InventoryLegacyPlatformTeam(ctx context.Context, now time.Time) (LegacyPlatformTeamInventory, error) {
	var report LegacyPlatformTeamInventory
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return report.scan(tx, now)
	}, &sql.TxOptions{ReadOnly: true, Isolation: sql.LevelRepeatableRead})
	if err != nil {
		return LegacyPlatformTeamInventory{}, fmt.Errorf("inventory legacy platform team: %w", err)
	}
	return report, nil
}

func (report *LegacyPlatformTeamInventory) scan(tx *gorm.DB, now time.Time) error {
	var ids []uuid.UUID
	err := tx.Table("platform_role_bindings AS b").Joins("JOIN users u ON u.id = b.user_id").
		Where("u.status = ? AND b.status = ?", identity.UserStatusActive, team.BindingStatusActive).
		Where("b.role = ? AND b.scope = ?", team.PlatformRoleAdmin, team.PlatformScopePlatform).
		Where("b.effective_at <= ? AND (b.expires_at IS NULL OR b.expires_at > ?)", now.UTC(), now.UTC()).
		Distinct().Pluck("b.user_id", &ids).Error
	if err != nil {
		return err
	}
	report.EffectivePlatformAdmins = len(ids)

	var platform teamRow
	result := tx.Select("id", "status", "config_version").Where("platform_marker = 1").Limit(1).Find(&platform)
	if result.Error != nil || result.RowsAffected == 0 {
		return result.Error
	}
	report.TeamID, err = uuid.Parse(platform.ID)
	report.TeamStatus, report.ConfigVersion = team.TeamStatus(platform.Status), platform.ConfigVersion
	if err != nil {
		return err
	}
	admins := make(map[uuid.UUID]bool, len(ids))
	for _, id := range ids {
		admins[id] = true
	}
	if err := report.inventoryMembers(tx, admins, now); err != nil {
		return err
	}
	return report.inventoryReferences(tx)
}

// Confirmation binds an operator's decision to the ordered review, not just a team ID.
func (report LegacyPlatformTeamInventory) Confirmation() (string, error) {
	action, _ := report.Review()
	if action != PlatformTeamKeep && action != PlatformTeamRetire {
		return "", nil
	}
	data, err := json.Marshal(report)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s:%x", action, sha256.Sum256(data)), nil
}

// ApplyLegacyPlatformTeam is an offline upgrade step. Never run it at server startup.
// MariaDB SERIALIZABLE holds range locks during the reference and membership scans.
func (r *Repository) ApplyLegacyPlatformTeam(ctx context.Context, now time.Time, confirmation string) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var target teamRow
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("platform_marker = 1").Take(&target).Error; err != nil {
			return err
		}
		var report LegacyPlatformTeamInventory
		if err := report.scan(tx, now); err != nil {
			return err
		}
		expected, err := report.Confirmation()
		if err != nil {
			return err
		}
		if expected == "" || expected != confirmation || report.TeamID.String() != target.ID {
			return errors.New("platform team review changed or blocked; repeat review")
		}
		for _, m := range report.Memberships {
			if m.Origin == LegacySynthetic && m.Status == team.MembershipStatusActive {
				res := tx.Model(&membershipRow{}).Where("id = ? AND team_id = ? AND status = 'active'", m.ID, target.ID).
					Updates(map[string]any{"status": team.MembershipStatusRevoked, "version": gorm.Expr("version + 1"), "updated_at": now.UTC()})
				if res.Error != nil {
					return res.Error
				}
				if res.RowsAffected != 1 {
					return ErrMembershipVersionConflict
				}
			}
			if m.Origin == LegacySynthetic || !m.Current || report.TeamStatus != team.TeamStatusActive {
				if err := tx.Model(&userRow{}).Where("id = ? AND default_membership_id = ?", m.UserID, m.ID).UpdateColumn("default_membership_id", nil).Error; err != nil {
					return err
				}
			}
		}
		updates := map[string]any{"config_version": target.ConfigVersion + 1, "updated_at": now.UTC()}
		if action, _ := report.Review(); action == PlatformTeamKeep {
			updates["platform_marker"] = nil
			if target.Name == team.PlatformName {
				updates["name"] = "原业务团队"
			}
		} else {
			// Keep the marker on disabled history to exclude it from business counts.
			updates["status"] = team.TeamStatusDisabled
		}
		res := tx.Model(&target).Where("platform_marker = 1 AND config_version = ?", target.ConfigVersion).Updates(updates)
		if res.Error == nil && res.RowsAffected != 1 {
			return errors.New("legacy platform team changed during migration")
		}
		return res.Error
	}, &sql.TxOptions{Isolation: sql.LevelSerializable})
}

func (report *LegacyPlatformTeamInventory) inventoryMembers(tx *gorm.DB, admins map[uuid.UUID]bool, now time.Time) error {
	// activeMemberships would hide non-admins and stale defaults on the marked team.
	var rows []membershipRow
	if err := tx.Where("team_id = ?", report.TeamID).Order("id").Find(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		m, err := mapMembership(row)
		if err != nil {
			return err
		}
		origin := LegacyUnknown
		switch m.Source {
		case "bootstrap", "platform-role":
			origin = LegacySynthetic
		case "control-plane-command", "account-create":
			origin = LegacyExplicit
		}
		report.Memberships = append(report.Memberships, LegacyPlatformMembership{
			ID: m.ID, UserID: m.UserID, Role: m.Role, Status: m.Status,
			Current: m.EffectiveAtTime(now), PlatformAdmin: admins[m.UserID], Origin: origin,
		})
	}
	// The preference is nullable and has no ownership constraint in schema 58.
	return tx.Table("users AS u").Select("u.id AS user_id, m.id AS membership_id").
		Joins("JOIN team_memberships m ON m.id = u.default_membership_id").
		Where("m.team_id = ?", report.TeamID).Order("u.id").Scan(&report.DefaultReferences).Error
}

func (report *LegacyPlatformTeamInventory) inventoryReferences(tx *gorm.DB) error {
	// Require all schema 58 team_id tables, including history. A missing table
	// or failed read must not look like a team with no business references.
	tables := []string{
		"operations", "projects", "workspaces", "development_environments", "workspace_access_tickets",
		"workspace_access_sessions", "credentials", "model_providers", "model_bindings", "repository_caches",
		"project_ci_configs", "project_ci_runs", "team_registries", "team_delivery_environments",
		"team_deployment_targets", "team_project_quotas", "artifacts", "artifact_origins", "verifications",
		"applications", "application_versions", "components", "component_dependencies", "releases",
		"release_components", "application_bindings", "environment_config_versions", "binding_claims",
		"deployments", "runtime_observations", "runtime_events", "runtime_log_access", "approval_policies",
		"promotion_approvals", "discovery_imports", "discovery_receipts", "telemetry_log_access",
		"discovery_handovers", "namespace_grants", "resource_submissions", "resource_heads",
		workflowDefinitions, "team_ci_secret_refs", "resource_log_access",
	}
	report.BusinessReferences = make(map[string]int64)
	for _, name := range tables {
		var count int64
		if err := tx.Table(name).Where("team_id = ?", report.TeamID).Count(&count).Error; err != nil {
			return fmt.Errorf("count %s: %w", name, err)
		}
		if count > 0 {
			report.BusinessReferences[name] = count
		}
	}
	return nil
}
