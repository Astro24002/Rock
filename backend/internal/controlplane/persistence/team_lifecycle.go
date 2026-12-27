package persistence

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"rock/internal/controlplane/team"
)

var (
	ErrInvalidTeamChange = errors.New("invalid team change")
	ErrTeamConflict      = errors.New("team version or status conflict")
	ErrTeamBlocked       = errors.New("team has business references")
)

type teamChangeRow struct {
	ID          string `gorm:"primaryKey"`
	TeamID      string `gorm:"uniqueIndex:uk_team_change_version"`
	ActorID     string `gorm:"uniqueIndex:uk_team_change_key"`
	RequestID   string
	KeyHash     string `gorm:"uniqueIndex:uk_team_change_key"`
	CommandHash string
	Action      string
	Version     int `gorm:"uniqueIndex:uk_team_change_version"`
	CreatedAt   time.Time
}

func (teamChangeRow) TableName() string { return "team_changes" }

type TeamChange struct {
	ExpectedVersion int              `json:"expected_version"`
	Name            *string          `json:"name,omitempty"`
	Note            *string          `json:"note,omitempty"`
	Status          *team.TeamStatus `json:"status,omitempty"`
	ConfirmResume   bool             `json:"confirm_resume,omitempty"`
	ConfirmName     string           `json:"confirm_name,omitempty"`
}

type TeamChangeResult struct {
	OperationID string           `json:"operation_id"`
	Version     int              `json:"version"`
	Blockers    map[string]int64 `json:"blockers,omitempty"`
}

func (in *TeamChange) normalize(remove bool) error {
	edit := in.Name != nil || in.Note != nil
	if in.ExpectedVersion <= 0 || remove != (!edit && in.Status == nil && !in.ConfirmResume) ||
		!remove && in.ConfirmName != "" || in.ConfirmResume && (edit || in.Status != nil) {
		return ErrInvalidTeamChange
	}
	if in.Status != nil && *in.Status != team.TeamStatusActive && *in.Status != team.TeamStatusDisabled {
		return ErrInvalidTeamChange
	}
	if in.Name != nil {
		name := strings.TrimSpace(*in.Name)
		if !team.ValidProfile(name, "") || team.Reserved("", name) {
			return ErrInvalidTeamChange
		}
		in.Name = &name
	}
	if in.Note != nil {
		note := strings.TrimSpace(*in.Note)
		if !team.ValidProfile("team", note) {
			return ErrInvalidTeamChange
		}
		in.Note = &note
	}
	return nil
}

// Lock before looking up the receipt: a retry of a successful delete must
// replay its original operation even though the team is no longer visible.
func (r *Repository) ChangeTeam(ctx context.Context, actor, id uuid.UUID, key, requestID string, in TeamChange, remove bool, now time.Time) (TeamChangeResult, error) {
	var result TeamChangeResult
	if actor == uuid.Nil || id == uuid.Nil || key == "" || in.normalize(remove) != nil {
		return result, ErrInvalidTeamChange
	}
	payload, err := json.Marshal(struct {
		ID     uuid.UUID
		Remove bool
		Change TeamChange
	}{id, remove, in})
	if err != nil {
		return result, err
	}
	keyHash := fmt.Sprintf("%x", sha256.Sum256([]byte(key)))
	hash := fmt.Sprintf("%x", sha256.Sum256(payload))
	now = now.UTC()
	err = r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row teamRow
		lock := clause.Locking{Strength: "UPDATE"}
		if err := tx.Clauses(lock).Where("id=? AND platform_marker IS NULL", id).Take(&row).Error; err != nil {
			return err
		}
		if _, err := NewRepository(tx.Clauses(clause.Locking{Strength: "SHARE"}).Session(&gorm.Session{})).FindEffectivePlatformAdmin(ctx, actor, now); err != nil {
			return err
		}
		var previous teamChangeRow
		found := tx.Where("actor_id=? AND key_hash=?", actor, keyHash).Limit(1).Find(&previous)
		if found.Error != nil {
			return found.Error
		}
		if found.RowsAffected != 0 {
			if previous.CommandHash != hash {
				return ErrOperationIdempotencyConflict
			}
			result.OperationID, result.Version = previous.ID, previous.Version
			return nil
		}
		if row.DeletedAt != nil {
			return gorm.ErrRecordNotFound
		}
		if row.ConfigVersion != in.ExpectedVersion || remove && in.ConfirmName != "" && row.Name != in.ConfirmName {
			return ErrTeamConflict
		}
		updates := map[string]any{"config_version": row.ConfigVersion + 1, "updated_at": now}
		action := "update"
		if in.Name != nil {
			updates["name"] = *in.Name
		}
		if in.Note != nil {
			updates["note"] = *in.Note
		}
		switch {
		case remove:
			counts, err := teamReferences(tx, row.ID)
			if err != nil {
				return err
			}
			if len(counts) != 0 {
				result.Blockers = counts
				return ErrTeamBlocked
			}
			members := tx.Model(&membershipRow{}).Select("id").Where("team_id=?", id)
			if err := tx.Model(&userRow{}).Where("default_membership_id IN (?)", members).Update("default_membership_id", nil).Error; err != nil {
				return err
			}
			if err := tx.Model(&membershipRow{}).Where("team_id=? AND status='active'", id).Updates(map[string]any{"status": "revoked", "version": gorm.Expr("version+1"), "updated_at": now}).Error; err != nil {
				return err
			}
			action, updates["status"], updates["deleted_at"] = "delete", team.TeamStatusDisabled, now
		case in.ConfirmResume:
			if row.Status != "active" {
				return ErrTeamConflict
			}
			res := tx.Where("team_id=?", id).Delete(&teamDispatchHold{})
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				return ErrTeamConflict
			}
			action = "resume"
		case in.Status != nil && string(*in.Status) != row.Status:
			updates["status"] = *in.Status
			action = "enable"
			if *in.Status == team.TeamStatusDisabled {
				action = "disable"
			}
			// Suspended teams from before schema 60 may have no holds yet.
			if err := holdTeamDispatch(tx, row.ID); err != nil {
				return err
			}
		}
		res := tx.Model(&teamRow{}).Where("id=? AND config_version=? AND deleted_at IS NULL", id, in.ExpectedVersion).Updates(updates)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrTeamConflict
		}
		result.OperationID, result.Version = uuid.NewString(), row.ConfigVersion+1
		return tx.Create(&teamChangeRow{ID: result.OperationID, TeamID: row.ID, ActorID: actor.String(), RequestID: requestID, KeyHash: keyHash, CommandHash: hash, Action: action, Version: result.Version, CreatedAt: now}).Error
	})
	return result, err
}

type TeamResources struct {
	Version int              `json:"version"`
	Counts  map[string]int64 `json:"counts"`
	Paused  int64            `json:"paused"`
}

func (r *Repository) TeamResources(ctx context.Context, id uuid.UUID) (TeamResources, error) {
	var result TeamResources
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row teamRow
		if err := tx.Where("id=? AND platform_marker IS NULL AND deleted_at IS NULL", id).Take(&row).Error; err != nil {
			return err
		}
		result.Version = row.ConfigVersion
		if err := tx.Model(&teamDispatchHold{}).Where("team_id=?", id).Count(&result.Paused).Error; err != nil {
			return err
		}
		counts, err := teamReferences(tx, row.ID)
		result.Counts = counts
		return err
	})
	return result, err
}

// Only return aggregate counts. History, quota overrides and memberships are
// intentionally not dependencies. Required schema reads fail closed.
func teamReferences(tx *gorm.DB, id string) (map[string]int64, error) {
	checks := map[string]string{
		"projects": "", "applications": "", "deployments": "", "application_bindings": "", "releases": "",
		"team_delivery_environments": "", "team_deployment_targets": "", "namespace_grants": "",
		"workspaces": "status <> 'recycled'", "development_environments": "", "credentials": "status='active'",
		"team_registries": "", "model_providers": "", "model_bindings": "", "artifacts": "",
		"platform_registry_grants": "", "platform_image_copies": "status IN ('queued','running','cancelling')",
		"project_ci_runs": "status IN ('pending','running')", "verifications": "status IN ('pending','running')",
		"resource_submissions": "status IN ('creating','uncertain')", "operations": "status='pending'",
	}
	if tx.Migrator().HasColumn("team_delivery_environments", "deleted_at") {
		checks["team_delivery_environments"] = "deleted_at IS NULL"
		checks["team_deployment_targets"] = "environment_id NOT IN (SELECT id FROM team_delivery_environments WHERE deleted_at IS NOT NULL)"
	}
	if tx.Migrator().HasTable("namespace_lifecycle") {
		checks["namespace_lifecycle"] = "status NOT IN ('completed','conflict')"
	}
	if tx.Migrator().HasTable("environment_type_teams") {
		checks["environment_type_teams"] = ""
	}
	for _, name := range []string{workflowDefinitions, "team_ci_secret_refs"} {
		if tx.Dialector.Name() != "sqlite" || tx.Migrator().HasTable(name) {
			checks[name] = ""
		}
	}
	counts := make(map[string]int64)
	for table, where := range checks {
		var count int64
		query := tx.Table(table).Where("team_id=?", id)
		if where != "" {
			query = query.Where(where)
		}
		if err := query.Count(&count).Error; err != nil {
			return nil, err
		}
		if count > 0 {
			counts[table] = count
		}
	}
	var tasks int64
	err := tx.Table("outbox_messages m").Joins("JOIN operations o ON o.id=m.operation_id").Where("o.team_id=? AND m.status IN ('pending','processing')", id).
		Where("m.event_type LIKE ? OR m.event_type='artifact.discovered'", "%.requested").Count(&tasks).Error
	if tasks > 0 {
		counts["outbox"] = tasks
	}
	return counts, err
}
