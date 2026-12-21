package persistence

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"rock/internal/controlplane/project"
)

type projectYearSequence struct {
	YearKey    int `gorm:"primaryKey;autoIncrement:false"`
	LastNumber int
}

type teamProjectQuota struct {
	TeamID        string `gorm:"primaryKey;type:char(36)"`
	project.Quota `gorm:"embedded"`
}

func (teamProjectQuota) TableName() string { return "team_project_quotas" }

func (r *Repository) ProjectQuota(ctx context.Context, id uuid.UUID) (project.Quota, error) {
	var row teamProjectQuota
	err := r.db.WithContext(ctx).Where("team_id = ?", id.String()).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return project.DefaultQuota(), nil
	}
	return row.Quota, err
}

func (r *Repository) SetProjectQuota(ctx context.Context, id uuid.UUID, q project.Quota) error {
	row := teamProjectQuota{TeamID: id.String(), Quota: q}
	return r.db.WithContext(ctx).Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "team_id"}}, DoUpdates: clause.AssignmentColumns([]string{"total_limit", "daily_limit", "monthly_limit"})}).Create(&row).Error
}

// Take current reads under the year lock; an idempotency lookup may already have established an older snapshot.
func (r *Repository) allocateProjectNumber(ctx context.Context, id uuid.UUID, now time.Time) (string, error) {
	db := r.db.WithContext(ctx)
	now = now.UTC()
	seq := projectYearSequence{YearKey: now.Year()}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&seq).Error; err != nil {
		return "", err
	}
	lock := clause.Locking{Strength: "UPDATE"}
	if err := db.Clauses(lock).First(&seq, "year_key = ?", now.Year()).Error; err != nil {
		return "", err
	}
	row := teamProjectQuota{TeamID: id.String(), Quota: project.DefaultQuota()}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
		return "", err
	}
	if err := db.Clauses(lock).Take(&row, "team_id = ?", id.String()).Error; err != nil {
		return "", err
	}
	var times []time.Time
	if err := db.Model(&projectRow{}).Clauses(lock).Where("team_id = ?", id.String()).Pluck("created_at", &times).Error; err != nil {
		return "", err
	}
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	month := day.AddDate(0, 0, 1-now.Day())
	var daily, monthly int
	for _, t := range times {
		if !t.Before(day) && t.Before(day.AddDate(0, 0, 1)) {
			daily++
		}
		if !t.Before(month) && t.Before(month.AddDate(0, 1, 0)) {
			monthly++
		}
	}
	switch {
	case len(times) >= row.Total:
		return "", project.ErrTotalLimit
	case daily >= row.Daily:
		return "", project.ErrDailyLimit
	case monthly >= row.Monthly:
		return "", project.ErrMonthlyLimit
	case seq.LastNumber >= 999:
		return "", project.ErrYearLimit
	}
	seq.LastNumber++
	if err := db.Model(&seq).Update("last_number", seq.LastNumber).Error; err != nil {
		return "", err
	}
	return fmt.Sprintf("R%02d%03d", now.Year()%100, seq.LastNumber), nil
}
