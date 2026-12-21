package persistence

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"rock/internal/controlplane/devenvironment"
)

var (
	ErrDevelopmentEnvironmentSlugExists    = errors.New("development environment slug already exists")
	ErrDevelopmentEnvironmentVersionExists = errors.New("development environment version already exists")
)

type developmentEnvironmentRow struct {
	ID          string    `gorm:"type:char(36);primaryKey"`
	TeamID      *string   `gorm:"type:char(36)"`
	OwnerUserID *string   `gorm:"type:char(36)"`
	Scope       string    `gorm:"type:varchar(20);not null;check:chk_dev_environments_scope,(scope = 'platform' AND team_id IS NULL AND owner_user_id IS NULL AND catalog_key = 'platform') OR (scope = 'user' AND team_id IS NOT NULL AND owner_user_id IS NOT NULL AND catalog_key = team_id)"`
	CatalogKey  string    `gorm:"type:varchar(36);not null;uniqueIndex:uk_dev_environments_catalog_slug,priority:1"`
	Slug        string    `gorm:"type:varchar(63);not null;uniqueIndex:uk_dev_environments_catalog_slug,priority:2"`
	Name        string    `gorm:"type:varchar(200);not null"`
	Description string    `gorm:"type:varchar(500);not null"`
	CreatedAt   time.Time `gorm:"not null"`
	Team        teamRow   `gorm:"foreignKey:TeamID;references:ID;constraint:OnUpdate:RESTRICT,OnDelete:RESTRICT"`
	Owner       userRow   `gorm:"foreignKey:OwnerUserID;references:ID;constraint:OnUpdate:RESTRICT,OnDelete:RESTRICT"`
}

func (developmentEnvironmentRow) TableName() string { return "development_environments" }

type developmentEnvironmentVersionRow struct {
	RegistryCredentialID *string                   `gorm:"type:char(36);index"`
	RegistryCredential   *credentialRow            `gorm:"foreignKey:RegistryCredentialID;references:ID;constraint:OnUpdate:RESTRICT,OnDelete:RESTRICT"`
	ID                   string                    `gorm:"type:char(36);primaryKey"`
	EnvironmentID        string                    `gorm:"type:char(36);not null;uniqueIndex:uk_dev_env_versions_name,priority:1"`
	Name                 string                    `gorm:"type:varchar(64);not null;uniqueIndex:uk_dev_env_versions_name,priority:2"`
	ImageReference       string                    `gorm:"type:varchar(2048);not null"`
	IDEPort              int                       `gorm:"column:ide_port;not null;check:chk_dev_env_versions_ports,ide_port BETWEEN 1 AND 65535 AND ssh_port BETWEEN 1 AND 65535 AND ide_port <> ssh_port"`
	IDEPath              string                    `gorm:"column:ide_path;type:varchar(1024);not null"`
	HealthcheckPath      string                    `gorm:"type:varchar(1024);not null"`
	SSHPort              int                       `gorm:"not null"`
	SSHUser              string                    `gorm:"type:varchar(32);not null;default:''"`
	RunUser              string                    `gorm:"type:varchar(65);not null"`
	StartupCommand       string                    `gorm:"type:json;not null"`
	AITools              string                    `gorm:"type:json;not null"`
	CreatedByUserID      string                    `gorm:"type:char(36);not null"`
	CreatedAt            time.Time                 `gorm:"not null"`
	Environment          developmentEnvironmentRow `gorm:"foreignKey:EnvironmentID;references:ID;constraint:OnUpdate:RESTRICT,OnDelete:RESTRICT"`
	Creator              userRow                   `gorm:"foreignKey:CreatedByUserID;references:ID;constraint:OnUpdate:RESTRICT,OnDelete:RESTRICT"`
}

func (developmentEnvironmentVersionRow) TableName() string { return "development_environment_versions" }

func (r *Repository) CreateDevelopmentEnvironment(ctx context.Context, value devenvironment.Environment) error {
	if err := value.Validate(); err != nil {
		return err
	}
	row := developmentEnvironmentRow{
		ID: value.ID.String(), TeamID: uuidStringPointer(value.TeamID), OwnerUserID: uuidStringPointer(value.OwnerUserID),
		Scope: string(value.Scope), CatalogKey: "platform", Slug: value.Slug, Name: value.Name, Description: value.Description, CreatedAt: value.CreatedAt,
	}
	if value.TeamID != nil {
		row.CatalogKey = value.TeamID.String()
	}
	err := r.db.WithContext(ctx).Omit("Team", "Owner").Create(&row).Error
	if catalogueDuplicate(err, "uk_dev_environments_catalog_slug", "development_environments.catalog_key") {
		return ErrDevelopmentEnvironmentSlugExists
	}
	return err
}

func (r *Repository) ListDevelopmentEnvironments(ctx context.Context, teamID uuid.UUID) ([]devenvironment.Environment, error) {
	var rows []developmentEnvironmentRow
	if err := r.db.WithContext(ctx).Where("scope = ? OR team_id = ?", string(devenvironment.ScopePlatform), teamID.String()).Order("scope ASC, slug ASC").Find(&rows).Error; err != nil {
		return nil, err
	}
	values := make([]devenvironment.Environment, 0, len(rows))
	for _, row := range rows {
		value, err := mapDevelopmentEnvironment(row)
		if err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, nil
}

func (r *Repository) FindDevelopmentEnvironment(ctx context.Context, id uuid.UUID) (devenvironment.Environment, error) {
	var row developmentEnvironmentRow
	if err := r.db.WithContext(ctx).First(&row, "id = ?", id.String()).Error; err != nil {
		return devenvironment.Environment{}, err
	}
	return mapDevelopmentEnvironment(row)
}

func (r *Repository) CreateDevelopmentEnvironmentVersion(ctx context.Context, value devenvironment.Version) error {
	if err := value.Validate(); err != nil {
		return err
	}
	command, err := json.Marshal(value.StartupCommand)
	if err != nil {
		return err
	}
	tools, err := json.Marshal(value.AITools)
	if err != nil {
		return err
	}
	row := developmentEnvironmentVersionRow{
		RegistryCredentialID: uuidStringPointer(value.RegistryCredentialID),
		ID:                   value.ID.String(), EnvironmentID: value.EnvironmentID.String(), Name: value.Name, ImageReference: value.ImageReference,
		IDEPort: value.IDEPort, IDEPath: value.IDEPath, HealthcheckPath: value.HealthcheckPath, SSHPort: value.SSHPort, RunUser: value.RunUser,
		SSHUser: value.SSHUser, StartupCommand: string(command), AITools: string(tools), CreatedByUserID: value.CreatedByUserID.String(), CreatedAt: value.CreatedAt,
	}
	err = r.db.WithContext(ctx).Omit("Environment", "Creator", "RegistryCredential").Create(&row).Error
	if catalogueDuplicate(err, "uk_dev_env_versions_name", "development_environment_versions.environment_id") {
		return ErrDevelopmentEnvironmentVersionExists
	}
	return err
}

func (r *Repository) ListDevelopmentEnvironmentVersions(ctx context.Context, environmentID uuid.UUID) ([]devenvironment.Version, error) {
	var rows []developmentEnvironmentVersionRow
	if err := r.db.WithContext(ctx).Where("environment_id = ?", environmentID.String()).Order("created_at DESC, id DESC").Find(&rows).Error; err != nil {
		return nil, err
	}
	values := make([]devenvironment.Version, 0, len(rows))
	for _, row := range rows {
		value, err := mapDevelopmentEnvironmentVersion(row)
		if err != nil {
			return nil, err
		}
		values = append(values, value)
	}
	return values, nil
}

func (r *Repository) FindDevelopmentEnvironmentVersion(ctx context.Context, id uuid.UUID) (devenvironment.Version, error) {
	var row developmentEnvironmentVersionRow
	if err := r.db.WithContext(ctx).First(&row, "id = ?", id.String()).Error; err != nil {
		return devenvironment.Version{}, err
	}
	return mapDevelopmentEnvironmentVersion(row)
}

func mapDevelopmentEnvironment(row developmentEnvironmentRow) (devenvironment.Environment, error) {
	var value devenvironment.Environment
	id, err := uuid.Parse(row.ID)
	if err != nil {
		return value, err
	}
	teamID, err := storedOptionalUUID(row.TeamID)
	if err != nil {
		return value, err
	}
	ownerID, err := storedOptionalUUID(row.OwnerUserID)
	if err != nil {
		return value, err
	}
	value = devenvironment.Environment{ID: id, TeamID: teamID, OwnerUserID: ownerID, Scope: devenvironment.Scope(row.Scope), Slug: row.Slug, Name: row.Name, Description: row.Description, CreatedAt: row.CreatedAt.UTC()}
	return value, value.Validate()
}

func mapDevelopmentEnvironmentVersion(row developmentEnvironmentVersionRow) (devenvironment.Version, error) {
	var value devenvironment.Version
	id, err := uuid.Parse(row.ID)
	if err != nil {
		return value, err
	}
	environmentID, err := uuid.Parse(row.EnvironmentID)
	if err != nil {
		return value, err
	}
	creatorID, err := uuid.Parse(row.CreatedByUserID)
	if err != nil {
		return value, err
	}
	value = devenvironment.Version{ID: id, EnvironmentID: environmentID, Name: row.Name, CreatedByUserID: creatorID, CreatedAt: row.CreatedAt.UTC(),
		Configuration: devenvironment.Configuration{ImageReference: row.ImageReference, IDEPort: row.IDEPort, IDEPath: row.IDEPath, HealthcheckPath: row.HealthcheckPath, SSHPort: row.SSHPort, RunUser: row.RunUser}}
	if err := json.Unmarshal([]byte(row.StartupCommand), &value.StartupCommand); err != nil {
		return value, fmt.Errorf("invalid stored startup command: %w", err)
	}
	value.SSHUser = row.SSHUser
	value.RegistryCredentialID, err = storedOptionalUUID(row.RegistryCredentialID)
	if err != nil {
		return value, err
	}
	if err := json.Unmarshal([]byte(row.AITools), &value.AITools); err != nil {
		return value, fmt.Errorf("invalid stored AI tools: %w", err)
	}
	return value, value.Validate()
}

func uuidStringPointer(value *uuid.UUID) *string {
	if value == nil {
		return nil
	}
	text := value.String()
	return &text
}
func storedOptionalUUID(value *string) (*uuid.UUID, error) {
	if value == nil {
		return nil, nil
	}
	id, err := uuid.Parse(*value)
	return &id, err
}
func catalogueDuplicate(err error, index, column string) bool {
	if err == nil {
		return false
	}
	message := strings.ToLower(err.Error())
	return (strings.Contains(message, "unique") || strings.Contains(message, "duplicate")) && (strings.Contains(message, index) || strings.Contains(message, column))
}
