package persistence

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/devenvironment"
	"rock/internal/controlplane/environmentbuild"
	"rock/internal/controlplane/outbox"
	"rock/internal/controlplane/team"
)

type environmentBuildRow struct {
	PublishCredentialID *string                          `gorm:"type:char(36);index:idx_env_builds_publish_credential;check:chk_env_builds_publish_target,publish_credential_id IS NULL OR registry_prefix <> ''"`
	RegistryPrefix      string                           `gorm:"type:varchar(512);not null;default:''"`
	PublishCredential   *credentialRow                   `gorm:"foreignKey:PublishCredentialID;references:ID;constraint:OnUpdate:RESTRICT,OnDelete:RESTRICT"`
	ID                  string                           `gorm:"type:char(36);primaryKey"`
	OperationID         string                           `gorm:"type:char(36);not null;uniqueIndex:uk_env_builds_operation"`
	EnvironmentID       string                           `gorm:"type:char(36);not null;index:idx_env_builds_created,priority:1"`
	ActiveEnvironmentID *string                          `gorm:"type:char(36);uniqueIndex:uk_env_builds_active;check:chk_env_builds_active,(status IN ('pending','running') AND active_environment_id = environment_id AND active_environment_id IS NOT NULL) OR (status IN ('succeeded','failed') AND active_environment_id IS NULL)"`
	SourceVersionID     string                           `gorm:"type:char(36);not null"`
	VersionID           string                           `gorm:"type:char(36);not null;uniqueIndex:uk_env_builds_version"`
	Name                string                           `gorm:"type:varchar(64);not null"`
	Script              string                           `gorm:"type:text;not null"`
	RequestedByUserID   string                           `gorm:"type:char(36);not null"`
	Status              string                           `gorm:"type:varchar(20);not null;check:chk_env_builds_status,status IN ('pending','running','succeeded','failed')"`
	Phase               string                           `gorm:"type:varchar(40);not null"`
	ImageReference      string                           `gorm:"type:varchar(2048);not null"`
	ErrorCode           string                           `gorm:"type:varchar(100);not null"`
	CreatedAt           time.Time                        `gorm:"not null;index:idx_env_builds_created,priority:2"`
	UpdatedAt           time.Time                        `gorm:"not null"`
	Environment         developmentEnvironmentRow        `gorm:"foreignKey:EnvironmentID;references:ID;constraint:OnUpdate:RESTRICT,OnDelete:RESTRICT"`
	Source              developmentEnvironmentVersionRow `gorm:"foreignKey:SourceVersionID;references:ID;constraint:OnUpdate:RESTRICT,OnDelete:RESTRICT"`
	Requester           userRow                          `gorm:"foreignKey:RequestedByUserID;references:ID;constraint:OnUpdate:RESTRICT,OnDelete:RESTRICT"`
	Operation           operationRow                     `gorm:"foreignKey:OperationID;references:ID;constraint:OnUpdate:RESTRICT,OnDelete:RESTRICT"`
}

func (environmentBuildRow) TableName() string { return "development_environment_builds" }

func (r *Repository) CreateEnvironmentBuild(ctx context.Context, b environmentbuild.Build) error {
	var count int64
	if err := r.db.WithContext(ctx).Model(&developmentEnvironmentVersionRow{}).Where("environment_id = ? AND name = ?", b.EnvironmentID.String(), b.Name).Count(&count).Error; err != nil {
		return err
	}
	if count != 0 {
		return ErrDevelopmentEnvironmentVersionExists
	}
	active := b.EnvironmentID.String()
	row := environmentBuildRow{ID: b.ID.String(), OperationID: b.ID.String(), EnvironmentID: active, ActiveEnvironmentID: &active, SourceVersionID: b.SourceVersionID.String(), VersionID: b.VersionID.String(), Name: b.Name, Script: b.Script, RequestedByUserID: b.RequestedByUserID.String(), Status: b.Status, Phase: b.Phase, CreatedAt: b.CreatedAt, UpdatedAt: b.UpdatedAt}
	row.RegistryPrefix = b.RegistryPrefix
	if b.PublishCredentialID != nil {
		id := b.PublishCredentialID.String()
		row.PublishCredentialID = &id
	}
	err := r.db.WithContext(ctx).Omit("Environment", "Source", "Requester", "Operation", "PublishCredential").Create(&row).Error
	if catalogueDuplicate(err, "uk_env_builds_active", "development_environment_builds.active_environment_id") {
		return environmentbuild.ErrInProgress
	}
	return err
}
func mapEnvironmentBuild(row environmentBuildRow) (environmentbuild.Build, error) {
	b := environmentbuild.Build{Name: row.Name, Script: row.Script, Status: row.Status, Phase: row.Phase, ImageReference: row.ImageReference, ErrorCode: row.ErrorCode, CreatedAt: row.CreatedAt.UTC(), UpdatedAt: row.UpdatedAt.UTC()}
	b.RegistryPrefix = row.RegistryPrefix
	if row.PublishCredentialID != nil {
		id, err := uuid.Parse(*row.PublishCredentialID)
		if err != nil {
			return b, err
		}
		b.PublishCredentialID = &id
	}
	for target, value := range map[*uuid.UUID]string{&b.ID: row.ID, &b.EnvironmentID: row.EnvironmentID, &b.SourceVersionID: row.SourceVersionID, &b.VersionID: row.VersionID, &b.RequestedByUserID: row.RequestedByUserID} {
		id, err := uuid.Parse(value)
		if err != nil {
			return b, err
		}
		*target = id
	}
	return b, nil
}
func (r *Repository) ListEnvironmentBuilds(ctx context.Context, id uuid.UUID) ([]environmentbuild.Build, error) {
	var rows []environmentBuildRow
	if err := r.db.WithContext(ctx).Where("environment_id = ?", id.String()).Order("created_at DESC, id DESC").Limit(10).Find(&rows).Error; err != nil {
		return nil, err
	}
	values := make([]environmentbuild.Build, 0, len(rows))
	for _, row := range rows {
		b, err := mapEnvironmentBuild(row)
		if err != nil {
			return nil, err
		}
		values = append(values, b)
	}
	return values, nil
}
func (r *Repository) ClaimEnvironmentBuild(ctx context.Context, now time.Time, lease time.Duration) (environmentbuild.Claim, error) {
	var c environmentbuild.Claim
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var event outboxRow
		q := tx.Where("event_type = ? AND aggregate_type = ?", outbox.EventEnvironmentBuildRequested, outbox.AggregateTypeEnvironmentBuild).Scopes(runtimeAvailable(now)).Order("created_at ASC, id ASC")
		if tx.Dialector.Name() != "sqlite" {
			q = q.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"})
		}
		if err := q.First(&event).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return environmentbuild.ErrNoWork
			}
			return err
		}
		var row environmentBuildRow
		if err := tx.First(&row, "id = ?", event.AggregateID).Error; err != nil {
			return err
		}
		if row.Status != "pending" && row.Status != "running" {
			return errors.New("environment build event state mismatch")
		}
		var err error
		c.MessageID, err = uuid.Parse(event.ID)
		if err != nil {
			return err
		}
		c.BuildID, err = uuid.Parse(event.AggregateID)
		if err != nil {
			return err
		}
		c.Token = uuid.New()
		if err := tx.Model(&outboxRow{}).Where("id = ?", event.ID).Updates(map[string]any{"status": outbox.StatusProcessing, "lease_token": c.Token.String(), "lease_until": now.Add(lease), "attempts": gorm.Expr("attempts + 1"), "updated_at": now}).Error; err != nil {
			return err
		}
		return tx.Model(&environmentBuildRow{}).Where("id = ?", row.ID).Updates(map[string]any{"status": "running", "phase": "starting", "updated_at": now}).Error
	})
	return c, err
}
func (r *Repository) environmentBuildLease(ctx context.Context, c environmentbuild.Claim, now time.Time) *gorm.DB {
	return r.db.WithContext(ctx).Model(&outboxRow{}).Where("id = ? AND aggregate_id = ? AND event_type = ? AND status = ? AND lease_token = ? AND lease_until >= ?", c.MessageID.String(), c.BuildID.String(), outbox.EventEnvironmentBuildRequested, outbox.StatusProcessing, c.Token.String(), now)
}
func (r *Repository) RenewEnvironmentBuild(ctx context.Context, c environmentbuild.Claim, now time.Time, lease time.Duration) error {
	res := r.environmentBuildLease(ctx, c, now).Updates(map[string]any{"lease_until": now.Add(lease), "updated_at": now})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return environmentbuild.ErrLeaseLost
	}
	return nil
}
func (r *Repository) LoadEnvironmentBuild(ctx context.Context, c environmentbuild.Claim) (environmentbuild.Input, error) {
	var in environmentbuild.Input
	var row environmentBuildRow
	if err := r.db.WithContext(ctx).First(&row, "id = ?", c.BuildID.String()).Error; err != nil {
		return in, err
	}
	b, err := mapEnvironmentBuild(row)
	if err != nil {
		return in, err
	}
	in.Build = b
	source, err := r.FindDevelopmentEnvironmentVersion(ctx, b.SourceVersionID)
	if err != nil {
		return in, err
	}
	in.Source = source
	env, err := r.FindDevelopmentEnvironment(ctx, b.EnvironmentID)
	if err != nil {
		return in, err
	}
	if env.TeamID != nil {
		ownerTeam, err := r.FindTeam(ctx, *env.TeamID)
		if err != nil {
			return in, err
		}
		if ownerTeam.Status != team.TeamStatusActive {
			return in, environmentbuild.Fail("ENVIRONMENT_BUILD_NOT_AUTHORIZED")
		}
	}
	user, err := r.FindUser(ctx, b.RequestedByUserID)
	if err != nil {
		return in, err
	}
	if !user.IsActive() {
		return in, environmentbuild.Fail("ENVIRONMENT_BUILD_NOT_AUTHORIZED")
	}
	now := time.Now().UTC()
	_, err = r.FindEffectivePlatformAdmin(ctx, user.ID, now)
	if err != nil {
		if !errors.Is(err, team.ErrPlatformRoleRequired) {
			return in, err
		}
		if env.TeamID == nil {
			return in, environmentbuild.Fail("ENVIRONMENT_BUILD_NOT_AUTHORIZED")
		}
		member, err := r.FindEffectiveMembership(ctx, user.ID, *env.TeamID, now)
		if errors.Is(err, team.ErrAccessDenied) {
			return in, environmentbuild.Fail("ENVIRONMENT_BUILD_NOT_AUTHORIZED")
		}
		if err != nil {
			return in, err
		}
		if !member.Membership.Role.Has(team.RoleAdmin) && (!member.Membership.Role.Has(team.RoleDeveloper) || env.OwnerUserID == nil || *env.OwnerUserID != user.ID) {
			return in, environmentbuild.Fail("ENVIRONMENT_BUILD_NOT_AUTHORIZED")
		}
	}
	base, err := r.FindDevelopmentEnvironment(ctx, source.EnvironmentID)
	if err != nil {
		return in, err
	}
	if (env.TeamID == nil && base.Scope != devenvironment.ScopePlatform) || (env.TeamID != nil && !base.VisibleTo(*env.TeamID)) {
		return in, environmentbuild.Fail("ENVIRONMENT_BUILD_NOT_AUTHORIZED")
	}
	if b.PublishCredentialID != nil {
		if env.TeamID == nil || !environmentbuild.ValidRegistryPrefix(b.RegistryPrefix) {
			return in, environmentbuild.Fail("REGISTRY_CREDENTIAL_UNAVAILABLE")
		}
		m, err := r.FindUsableRegistryCredential(ctx, *env.TeamID, *b.PublishCredentialID, b.RegistryPrefix+"/output", now)
		if errors.Is(err, credential.ErrNotFound) || (err == nil && m.OwnerUserID != b.RequestedByUserID) {
			return in, environmentbuild.Fail("REGISTRY_CREDENTIAL_UNAVAILABLE")
		}
		if err != nil {
			return in, err
		}
	}
	return in, nil
}
func (r *Repository) ObserveEnvironmentBuild(ctx context.Context, c environmentbuild.Claim, phase, image string, now time.Time) error {
	return r.writeEnvironmentBuild(ctx, c, phase, image, nil, now)
}
func (r *Repository) FinishEnvironmentBuild(ctx context.Context, c environmentbuild.Claim, image, code string, now time.Time) error {
	return r.writeEnvironmentBuild(ctx, c, "complete", image, &code, now)
}
func (r *Repository) writeEnvironmentBuild(ctx context.Context, c environmentbuild.Claim, phase, image string, code *string, now time.Time) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var event outboxRow
		q := NewRepository(tx).environmentBuildLease(ctx, c, now)
		if tx.Dialector.Name() != "sqlite" {
			q = q.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		if err := q.First(&event).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return environmentbuild.ErrLeaseLost
			}
			return err
		}
		updates := map[string]any{"phase": phase, "updated_at": now}
		if code != nil {
			finalCode := *code
			if finalCode == "" {
				in, err := NewRepository(tx).LoadEnvironmentBuild(ctx, c)
				if err != nil {
					var denial *environmentbuild.Failure
					if !errors.As(err, &denial) {
						return err
					}
					finalCode = denial.Code
				} else if !devenvironment.ValidImageReference(image) || (in.Build.RegistryPrefix != "" && !strings.HasPrefix(image, in.Build.RegistryPrefix+"/")) {
					finalCode = "ENVIRONMENT_BUILD_OUTPUT_INVALID"
				} else {
					v := devenvironment.Version{ID: in.Build.VersionID, EnvironmentID: in.Build.EnvironmentID, Name: in.Build.Name, Configuration: in.Source.Configuration, CreatedByUserID: in.Build.RequestedByUserID, CreatedAt: now}
					v.ImageReference = image
					v.RegistryCredentialID = in.Build.PublishCredentialID
					err = NewRepository(tx).CreateDevelopmentEnvironmentVersion(ctx, v)
					if errors.Is(err, ErrDevelopmentEnvironmentVersionExists) {
						finalCode = "DEVELOPMENT_ENVIRONMENT_VERSION_EXISTS"
					} else if err != nil {
						return err
					}
				}
			}
			status, eventStatus := "succeeded", outbox.StatusPublished
			if finalCode != "" {
				status, eventStatus = "failed", outbox.StatusFailed
				image = ""
			}
			updates["status"], updates["error_code"], updates["active_environment_id"], updates["image_reference"] = status, finalCode, nil, image
			if err := tx.Model(&outboxRow{}).Where("id = ?", event.ID).Updates(map[string]any{"status": eventStatus, "last_error": finalCode, "lease_token": nil, "lease_until": nil, "updated_at": now}).Error; err != nil {
				return err
			}
		}
		res := tx.Model(&environmentBuildRow{}).Where("id = ? AND status = ?", c.BuildID.String(), "running").Updates(updates)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return environmentbuild.ErrLeaseLost
		}
		return nil
	})
}
