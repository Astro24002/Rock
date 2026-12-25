package persistence

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
	_ "time/tzdata"
	"unicode"
	"unicode/utf8"

	"gorm.io/gorm"
	"rock/internal/controlplane/account"
	"rock/internal/controlplane/project"
)

type platformSetting struct {
	Section   string `gorm:"primaryKey;size:16"`
	Version   uint64
	Payload   string `gorm:"type:text"`
	UpdatedAt time.Time
}

type platformSettingChange struct {
	OperationID string `gorm:"primaryKey;size:36"`
	ActorID     string `gorm:"size:36;uniqueIndex:uk_setting_command"`
	Section     string `gorm:"size:16;uniqueIndex:uk_setting_command"`
	KeyHash     string `gorm:"size:64;uniqueIndex:uk_setting_command"`
	BodyHash    string `gorm:"size:64"`
	Version     uint64
	CreatedAt   time.Time
}

type brandImage struct {
	Kind          string `gorm:"primaryKey;size:8"`
	Width, Height int
	Content       []byte `gorm:"type:mediumblob"`
}

var (
	ErrInvalidSetting  = errors.New("invalid platform setting")
	ErrSettingConflict = errors.New("platform setting version or idempotency conflict")
)

type Announcement struct {
	Enabled     bool       `json:"enabled"`
	Text        string     `json:"text"`
	Level       string     `json:"level"`
	StartsAt    *time.Time `json:"starts_at"`
	EndsAt      *time.Time `json:"ends_at"`
	Dismissible bool       `json:"dismissible"`
}

func (a Announcement) Active(now time.Time) bool {
	return a.Enabled && (a.StartsAt == nil || !now.Before(*a.StartsAt)) && (a.EndsAt == nil || now.Before(*a.EndsAt))
}

type GeneralPolicy struct {
	Name            string        `json:"name"`
	Timezone        string        `json:"timezone"`
	Language        string        `json:"language"`
	ProjectDefaults project.Quota `json:"project_defaults"`
	Announcement    Announcement  `json:"announcement"`
}

type GeneralSettings struct {
	GeneralPolicy
	AnnouncementVersion uint64 `json:"announcement_version"`
	Logo                bool   `json:"logo"`
	Favicon             bool   `json:"favicon"`
}

func (g GeneralSettings) valid() bool {
	if g.Name == "" || strings.TrimSpace(g.Name) != g.Name || utf8.RuneCountInString(g.Name) > 48 || strings.IndexFunc(g.Name, unicode.IsControl) >= 0 || g.Language != "zh-CN" {
		return false
	}
	if g.Timezone == "" || g.Timezone == "Local" || len(g.Timezone) > 64 {
		return false
	}
	if _, err := time.LoadLocation(g.Timezone); err != nil {
		return false
	}
	q := g.ProjectDefaults
	for _, v := range []int{q.Total, q.Daily, q.Monthly} {
		if v < 0 || v > 2147483647 {
			return false
		}
	}
	a := g.Announcement
	if a.Enabled && strings.TrimSpace(a.Text) == "" || utf8.RuneCountInString(a.Text) > 1000 || strings.IndexFunc(a.Text, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' }) >= 0 {
		return false
	}
	if a.StartsAt != nil && a.EndsAt != nil && !a.EndsAt.After(*a.StartsAt) {
		return false
	}
	return a.Level == "info" || a.Level == "warning" || a.Level == "error"
}

type SecuritySettings struct {
	SessionHours      int `json:"session_hours"`
	MinPasswordLength int `json:"min_password_length"`
	MaxFailedAttempts int `json:"max_failed_attempts"`
	LockoutMinutes    int `json:"lockout_minutes"`
}

func (s SecuritySettings) valid() bool {
	return s.SessionHours >= 1 && s.SessionHours <= 24 && s.MinPasswordLength >= 8 && s.MinPasswordLength <= 64 && s.MaxFailedAttempts >= 1 && s.MaxFailedAttempts <= 5 && s.LockoutMinutes >= 15 && s.LockoutMinutes <= 1440
}

type RetentionPolicy struct {
	LoginDays int `json:"login_days"`
	AuditDays int `json:"audit_days"`
}

func (p RetentionPolicy) valid() bool {
	return p.LoginDays >= 1 && p.LoginDays <= 3650 && p.AuditDays >= 1 && p.AuditDays <= 3650
}

// Absence means a newly installed section. Never silently reset corrupt data or a failed read.
func readSetting[T interface{ valid() bool }](db *gorm.DB, section string, defaults T) (T, uint64, error) {
	var row platformSetting
	err := db.Where("section=?", section).Find(&row).Error
	if err != nil || row.Section == "" {
		return defaults, 1, err
	}
	var data T
	if err = json.Unmarshal([]byte(row.Payload), &data); err != nil || !data.valid() || row.Version == 0 {
		return data, 0, errors.New("unreadable platform setting")
	}
	return data, row.Version, nil
}

func (r *Repository) GeneralSettings(ctx context.Context) (GeneralSettings, uint64, error) {
	return readSetting(r.db.WithContext(ctx), "general", GeneralSettings{GeneralPolicy: GeneralPolicy{Name: "Rock", Timezone: "Asia/Shanghai", Language: "zh-CN", ProjectDefaults: project.DefaultQuota(), Announcement: Announcement{Level: "info", Dismissible: true}}})
}

func (r *Repository) DefaultProjectQuota(ctx context.Context) (project.Quota, error) {
	g, _, err := r.GeneralSettings(ctx)
	return g.ProjectDefaults, err
}

func (r *Repository) SecuritySettings(ctx context.Context) (SecuritySettings, uint64, error) {
	return readSetting(r.db.WithContext(ctx), "security", SecuritySettings(account.DefaultSecurityPolicy()))
}

func (r *Repository) AccountSecurity(ctx context.Context) (account.SecurityPolicy, error) {
	s, _, err := r.SecuritySettings(ctx)
	return account.SecurityPolicy(s), err
}

func (r *Repository) VersionedRetention(ctx context.Context) (RetentionPolicy, uint64, error) {
	return readSetting(r.db.WithContext(ctx), "retention", RetentionPolicy{LoginDays: 90, AuditDays: 180})
}

func (r *Repository) RetentionSettings(ctx context.Context) (RetentionPolicy, error) {
	p, _, err := r.VersionedRetention(ctx)
	return p, err
}

func (r *Repository) BrandImage(ctx context.Context, kind string) ([]byte, error) {
	var image brandImage
	err := r.db.WithContext(ctx).Where("kind=?", kind).Take(&image).Error
	return image.Content, err
}
