package persistence

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"rock/internal/controlplane/team"
)

// The external namespace policy is visible to the server, not the SQL migrator.
// Run once at startup, including upgrades where bootstrap is deliberately skipped.
func (r *Repository) EnsurePlatformTeam(ctx context.Context, now time.Time, namespaces func(uuid.UUID) ([]string, error)) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var bindings []platformRoleBindingRow
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("role = 'platform_admin' AND scope = 'platform' AND status = 'active' AND effective_at <= ? AND (expires_at IS NULL OR expires_at > ?)", now, now).Order("id").Find(&bindings).Error
		if err != nil || len(bindings) == 0 {
			return err
		}
		admins := map[string]bool{}
		for _, b := range bindings {
			admins[b.UserID] = true
		}
		var platform teamRow
		err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("platform_marker = 1").Take(&platform).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			platform, err = initializePlatformTeam(tx, now, admins, namespaces)
		}
		if err != nil {
			return err
		}
		repo := NewRepository(tx)
		for user := range admins {
			userID, teamID := uuid.MustParse(user), uuid.MustParse(platform.ID)
			_, err := repo.FindActiveMembership(ctx, userID, teamID)
			if err == nil {
				continue
			}
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return err
			}
			m := team.Membership{ID: uuid.New(), TeamID: teamID, UserID: userID, Role: team.RoleAdmin, Status: team.MembershipStatusActive, EffectiveAt: now, Source: "platform-role", Version: 1, CreatedAt: now, UpdatedAt: now}
			if err := repo.CreateMembership(ctx, m); err != nil {
				return err
			}
		}
		return nil
	})
}

func initializePlatformTeam(tx *gorm.DB, now time.Time, admins map[string]bool, namespaces func(uuid.UUID) ([]string, error)) (teamRow, error) {
	var old teamRow
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("slug = 'default' AND name = ?", "默认团队").Take(&old).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return teamRow{}, err
	}
	platform := rowFromTeam(team.Team{ID: uuid.New(), Slug: team.PlatformSlug, Name: team.PlatformName, Platform: true, Status: team.TeamStatusActive, ConfigVersion: 1, CreatedAt: now, UpdatedAt: now})
	// A pre-existing business team with the reserved slug is never promoted by name.
	var occupied int64
	if err := tx.Model(&teamRow{}).Where("slug = ?", platform.Slug).Count(&occupied).Error; err != nil {
		return teamRow{}, err
	}
	if occupied != 0 {
		platform.Slug += "-" + platform.ID
	}
	if old.ID != "" {
		empty, err := unusedBootstrapTeam(tx, old, admins, namespaces)
		if err != nil {
			return teamRow{}, err
		}
		if empty {
			platform.ID = old.ID
			return platform, tx.Model(&old).Updates(map[string]any{"slug": platform.Slug, "name": platform.Name, "platform_marker": true, "config_version": old.ConfigVersion + 1, "updated_at": now}).Error
		}
		// Preserve UUID and slug: projects, registry paths and namespace grants can reference them.
		if err := tx.Model(&old).Updates(map[string]any{"name": "原业务团队", "config_version": old.ConfigVersion + 1, "updated_at": now}).Error; err != nil {
			return teamRow{}, err
		}
	}
	return platform, tx.Create(&platform).Error
}

func unusedBootstrapTeam(tx *gorm.DB, old teamRow, admins map[string]bool, namespaces func(uuid.UUID) ([]string, error)) (bool, error) {
	if old.Status != "active" || old.ConfigVersion != 1 {
		return false, nil
	}
	grants, err := namespaces(uuid.MustParse(old.ID))
	if err != nil || len(grants) > 0 {
		return false, nil
	}
	var members []membershipRow
	if err := tx.Where("team_id = ?", old.ID).Find(&members).Error; err != nil {
		return false, err
	}
	if len(members) == 0 {
		return false, nil
	}
	for _, m := range members {
		if !admins[m.UserID] || m.Role != "admin" || m.Source != "bootstrap" || m.Status != "active" || m.ExpiresAt != nil {
			return false, nil
		}
	}
	// Include all team-scoped business and audit tables, even when no project exists.
	tables, err := tx.Migrator().GetTables()
	if err != nil {
		return false, err
	}
	for _, table := range tables {
		if table == "team_memberships" || !tx.Migrator().HasColumn(table, "team_id") {
			continue
		}
		var count int64
		if err := tx.Table(table).Where("team_id = ?", old.ID).Limit(1).Count(&count).Error; err != nil {
			return false, err
		}
		if count > 0 {
			return false, nil
		}
	}
	return true, nil
}
