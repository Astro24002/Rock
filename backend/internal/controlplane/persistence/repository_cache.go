package persistence

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"rock/internal/controlplane/project"
	"rock/internal/controlplane/repobrowse"
)

type repositoryCacheRow struct {
	ProjectID   string `gorm:"primaryKey;size:36"`
	TeamID      string `gorm:"size:36;not null"`
	ConfigKey   string `gorm:"size:64;not null"`
	Data        []byte `gorm:"type:longblob;not null"`
	SyncedAt    time.Time
	AttemptedAt time.Time `gorm:"index;not null"`
	LastError   string    `gorm:"size:64;not null"`
}

func (repositoryCacheRow) TableName() string { return "repository_caches" }

func (s *RepositoryBrowserSource) ReadLocal(ctx context.Context, p project.Project) (*repobrowse.LocalState, error) {
	var row repositoryCacheRow
	err := s.repository.db.WithContext(ctx).Where("project_id = ? AND team_id = ? AND config_key = ?", p.ID.String(), p.TeamID.String(), repobrowse.ConfigKey(p)).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, repobrowse.ErrUnavailable
	}
	var result repobrowse.LocalState
	if json.Unmarshal(row.Data, &result) != nil {
		return nil, repobrowse.ErrUnavailable
	}
	result.Overview.LastSyncError = row.LastError
	result.Overview.NextSyncAt = row.AttemptedAt.Add(repobrowse.SyncInterval)
	return &result, nil
}

func (s *RepositoryBrowserSource) SaveLocal(ctx context.Context, p project.Project, value repobrowse.LocalState) error {
	data, err := json.Marshal(value)
	if err != nil {
		return repobrowse.ErrUnavailable
	}
	if len(data) > 8*1024*1024 {
		return repobrowse.ErrLimit
	}
	return s.repository.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var current projectRow
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ? AND team_id = ?", p.ID.String(), p.TeamID.String()).First(&current).Error; err != nil {
			return repobrowse.ErrUnavailable
		}
		if current.ConfigVersion != p.ConfigVersion || current.RepositoryURL != p.RepositoryURL || current.DefaultBranch != p.DefaultBranch || !sameCredentialID(current.RepositoryCredentialID, p.RepositoryCredentialID) {
			return repobrowse.ErrExpired
		}
		row := repositoryCacheRow{ProjectID: p.ID.String(), TeamID: p.TeamID.String(), ConfigKey: repobrowse.ConfigKey(p), Data: data, SyncedAt: value.Overview.FetchedAt, AttemptedAt: value.Overview.FetchedAt}
		if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "project_id"}}, DoUpdates: clause.AssignmentColumns([]string{"team_id", "config_key", "data", "synced_at", "attempted_at", "last_error"})}).Create(&row).Error; err != nil {
			return repobrowse.ErrUnavailable
		}
		return nil
	})
}

func sameCredentialID(value *string, id *uuid.UUID) bool {
	if value == nil || id == nil {
		return value == nil && id == nil
	}
	return *value == id.String()
}

func (s *RepositoryBrowserSource) RecordSyncFailure(ctx context.Context, p project.Project, at time.Time, code string) error {
	if err := s.repository.db.WithContext(ctx).Model(&repositoryCacheRow{}).Where("project_id = ? AND team_id = ? AND config_key = ?", p.ID.String(), p.TeamID.String(), repobrowse.ConfigKey(p)).Updates(map[string]any{"attempted_at": at, "last_error": code}).Error; err != nil {
		return repobrowse.ErrUnavailable
	}
	return nil
}

func (s *RepositoryBrowserSource) DueRepositories(ctx context.Context, before time.Time) ([]repobrowse.SyncTarget, error) {
	var rows []repositoryCacheRow
	if err := s.repository.db.WithContext(ctx).Model(&repositoryCacheRow{}).Select("repository_caches.project_id, repository_caches.team_id").Joins("JOIN projects ON projects.id = repository_caches.project_id AND projects.team_id = repository_caches.team_id AND projects.status = 'active'").Joins("JOIN teams ON teams.id = repository_caches.team_id AND teams.status = 'active'").Where("repository_caches.attempted_at <= ?", before).Order("repository_caches.attempted_at, repository_caches.project_id").Limit(100).Find(&rows).Error; err != nil {
		return nil, repobrowse.ErrUnavailable
	}
	result := make([]repobrowse.SyncTarget, 0, len(rows))
	for _, row := range rows {
		result = append(result, repobrowse.SyncTarget{TeamID: uuid.MustParse(row.TeamID), ProjectID: uuid.MustParse(row.ProjectID)})
	}
	return result, nil
}
