package persistence

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"rock/internal/controlplane/environmentcheck"
	"rock/internal/controlplane/outbox"
	"rock/internal/controlplane/team"
)

type environmentCheckRow struct {
	OperationID       string                           `gorm:"type:char(36);not null;uniqueIndex:uk_env_checks_operation"`
	ID                string                           `gorm:"type:char(36);primaryKey"`
	VersionID         string                           `gorm:"type:char(36);not null;index:idx_env_checks_version_created,priority:1"`
	ActiveVersionID   *string                          `gorm:"type:char(36);uniqueIndex:uk_env_checks_active;check:chk_env_checks_active,(status IN ('pending','running') AND active_version_id = version_id AND active_version_id IS NOT NULL) OR (status IN ('passed','failed') AND active_version_id IS NULL)"`
	RequestedByUserID string                           `gorm:"type:char(36);not null"`
	ImageReference    string                           `gorm:"type:varchar(2048);not null"`
	Status            string                           `gorm:"type:varchar(20);not null;check:chk_env_checks_status,status IN ('pending','running','passed','failed')"`
	Phase             string                           `gorm:"type:varchar(40);not null"`
	ErrorCode         string                           `gorm:"type:varchar(100);not null"`
	Result            []byte                           `gorm:"type:json;not null"`
	CreatedAt         time.Time                        `gorm:"not null;index:idx_env_checks_version_created,priority:2"`
	UpdatedAt         time.Time                        `gorm:"not null"`
	Version           developmentEnvironmentVersionRow `gorm:"foreignKey:VersionID;references:ID;constraint:OnUpdate:RESTRICT,OnDelete:RESTRICT"`
	Requester         userRow                          `gorm:"foreignKey:RequestedByUserID;references:ID;constraint:OnUpdate:RESTRICT,OnDelete:RESTRICT"`
	Operation         operationRow                     `gorm:"foreignKey:OperationID;references:ID;constraint:OnUpdate:RESTRICT,OnDelete:RESTRICT"`
}

func (environmentCheckRow) TableName() string { return "development_environment_checks" }
func (r *Repository) CreateEnvironmentCheck(ctx context.Context, c environmentcheck.Check) error {
	data, err := json.Marshal(c.Result)
	if err != nil {
		return err
	}
	active := c.VersionID.String()
	row := environmentCheckRow{ID: c.ID.String(), VersionID: active, ActiveVersionID: &active, RequestedByUserID: c.RequestedByUserID.String(), ImageReference: c.ImageReference, Status: c.Status, Phase: c.Phase, Result: data, CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt}
	row.OperationID = c.ID.String()
	err = r.db.WithContext(ctx).Omit("Version", "Requester", "Operation").Create(&row).Error
	if catalogueDuplicate(err, "uk_env_checks_active", "development_environment_checks.active_version_id") {
		return environmentcheck.ErrInProgress
	}
	return err
}
func mapEnvironmentCheck(row environmentCheckRow) (environmentcheck.Check, error) {
	var c environmentcheck.Check
	var err error
	c.ID, err = uuid.Parse(row.ID)
	if err != nil {
		return c, err
	}
	c.VersionID, err = uuid.Parse(row.VersionID)
	if err != nil {
		return c, err
	}
	c.RequestedByUserID, err = uuid.Parse(row.RequestedByUserID)
	if err != nil {
		return c, err
	}
	c.ImageReference, c.Status, c.Phase, c.ErrorCode = row.ImageReference, row.Status, row.Phase, row.ErrorCode
	c.CreatedAt, c.UpdatedAt = row.CreatedAt.UTC(), row.UpdatedAt.UTC()
	err = json.Unmarshal(row.Result, &c.Result)
	return c, err
}
func (r *Repository) ListEnvironmentChecks(ctx context.Context, versionID uuid.UUID) ([]environmentcheck.Check, error) {
	var rows []environmentCheckRow
	if err := r.db.WithContext(ctx).Where("version_id = ?", versionID.String()).Order("created_at DESC, id DESC").Limit(10).Find(&rows).Error; err != nil {
		return nil, err
	}
	values := make([]environmentcheck.Check, 0, len(rows))
	for _, row := range rows {
		value, err := mapEnvironmentCheck(row)
		if err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, nil
}
func (r *Repository) ClaimEnvironmentCheck(ctx context.Context, now time.Time, lease time.Duration) (environmentcheck.Claim, error) {
	var claim environmentcheck.Claim
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row outboxRow
		query := tx.Where("event_type = ? AND aggregate_type = ?", outbox.EventEnvironmentCheckRequested, outbox.AggregateTypeEnvironmentCheck).Scopes(runtimeAvailable(now)).Order("created_at ASC, id ASC")
		if tx.Dialector.Name() != "sqlite" {
			query = query.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"})
		}
		if err := query.First(&row).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return environmentcheck.ErrNoWork
			}
			return err
		}
		messageID, err := uuid.Parse(row.ID)
		if err != nil {
			return err
		}
		id, err := uuid.Parse(row.AggregateID)
		if err != nil {
			return err
		}
		token := uuid.New()
		var value environmentCheckRow
		if err := tx.First(&value, "id = ?", row.AggregateID).Error; err != nil {
			return err
		}
		if value.Status != "pending" && value.Status != "running" {
			return errors.New("environment check state does not match event")
		}
		if err := tx.Model(&outboxRow{}).Where("id = ?", row.ID).Updates(map[string]any{"status": outbox.StatusProcessing, "lease_token": token.String(), "lease_until": now.Add(lease), "attempts": gorm.Expr("attempts + 1"), "updated_at": now}).Error; err != nil {
			return err
		}
		if err := tx.Model(&environmentCheckRow{}).Where("id = ?", row.AggregateID).Updates(map[string]any{"status": "running", "phase": "starting", "updated_at": now}).Error; err != nil {
			return err
		}
		claim = environmentcheck.Claim{MessageID: messageID, Token: token, CheckID: id}
		return nil
	})
	return claim, err
}
func (r *Repository) environmentCheckLease(ctx context.Context, c environmentcheck.Claim, now time.Time) *gorm.DB {
	return r.db.WithContext(ctx).Model(&outboxRow{}).Where("id = ? AND aggregate_id = ? AND event_type = ? AND status = ? AND lease_token = ? AND lease_until >= ?", c.MessageID.String(), c.CheckID.String(), outbox.EventEnvironmentCheckRequested, outbox.StatusProcessing, c.Token.String(), now)
}
func (r *Repository) RenewEnvironmentCheck(ctx context.Context, c environmentcheck.Claim, now time.Time, lease time.Duration) error {
	result := r.environmentCheckLease(ctx, c, now).Updates(map[string]any{"lease_until": now.Add(lease), "updated_at": now})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return environmentcheck.ErrLeaseLost
	}
	return nil
}
func (r *Repository) LoadEnvironmentCheck(ctx context.Context, c environmentcheck.Claim) (environmentcheck.Input, error) {
	var in environmentcheck.Input
	var row environmentCheckRow
	if err := r.db.WithContext(ctx).First(&row, "id = ?", c.CheckID.String()).Error; err != nil {
		return in, err
	}
	value, err := mapEnvironmentCheck(row)
	if err != nil {
		return in, err
	}
	in.Check = value
	version, err := r.FindDevelopmentEnvironmentVersion(ctx, value.VersionID)
	if err != nil {
		return in, err
	}
	in.Version = version
	if value.ImageReference != version.ImageReference {
		return in, environmentcheck.Fail("ENVIRONMENT_IMAGE_MISMATCH")
	}
	user, err := r.FindUser(ctx, value.RequestedByUserID)
	if err != nil {
		return in, err
	}
	if !user.IsActive() {
		return in, environmentcheck.Fail("ENVIRONMENT_CHECK_NOT_AUTHORIZED")
	}
	now := time.Now().UTC()
	_, err = r.FindEffectivePlatformAdmin(ctx, user.ID, now)
	if err == nil {
		return in, nil
	}
	if !errors.Is(err, team.ErrPlatformRoleRequired) {
		return in, err
	}
	env, err := r.FindDevelopmentEnvironment(ctx, version.EnvironmentID)
	if err != nil {
		return in, err
	}
	if env.TeamID == nil {
		return in, environmentcheck.Fail("ENVIRONMENT_CHECK_NOT_AUTHORIZED")
	}
	member, err := r.FindEffectiveMembership(ctx, user.ID, *env.TeamID, now)
	if errors.Is(err, team.ErrAccessDenied) {
		return in, environmentcheck.Fail("ENVIRONMENT_CHECK_NOT_AUTHORIZED")
	}
	if err != nil {
		return in, err
	}
	if !member.Membership.Role.Has(team.RoleAdmin) && (!member.Membership.Role.Has(team.RoleDeveloper) || env.OwnerUserID == nil || *env.OwnerUserID != user.ID) {
		return in, environmentcheck.Fail("ENVIRONMENT_CHECK_NOT_AUTHORIZED")
	}
	return in, nil
}
func (r *Repository) ObserveEnvironmentCheck(ctx context.Context, c environmentcheck.Claim, phase string, result environmentcheck.Result, now time.Time) error {
	return r.writeEnvironmentCheck(ctx, c, phase, result, nil, now)
}
func (r *Repository) FinishEnvironmentCheck(ctx context.Context, c environmentcheck.Claim, result environmentcheck.Result, code string, now time.Time) error {
	return r.writeEnvironmentCheck(ctx, c, "complete", result, &code, now)
}
func (r *Repository) writeEnvironmentCheck(ctx context.Context, c environmentcheck.Claim, phase string, value environmentcheck.Result, code *string, now time.Time) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var event outboxRow
		query := NewRepository(tx).environmentCheckLease(ctx, c, now)
		if tx.Dialector.Name() != "sqlite" {
			query = query.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		if err := query.First(&event).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return environmentcheck.ErrLeaseLost
			}
			return err
		}
		data, err := json.Marshal(value)
		if err != nil {
			return err
		}
		updates := map[string]any{"phase": phase, "result": data, "updated_at": now}
		if code != nil {
			status, eventStatus := "passed", outbox.StatusPublished
			if *code != "" {
				status, eventStatus = "failed", outbox.StatusFailed
			}
			updates["status"], updates["error_code"], updates["active_version_id"] = status, *code, nil
			if err := tx.Model(&outboxRow{}).Where("id = ?", event.ID).Updates(map[string]any{"status": eventStatus, "last_error": *code, "lease_token": nil, "lease_until": nil, "updated_at": now}).Error; err != nil {
				return err
			}
		}
		result := tx.Model(&environmentCheckRow{}).Where("id = ? AND status = ?", c.CheckID.String(), "running").Updates(updates)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return environmentcheck.ErrLeaseLost
		}
		return nil
	})
}
