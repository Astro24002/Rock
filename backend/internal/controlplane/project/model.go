package project

import (
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
)

type Status string

const StatusActive Status = "active"

type SourceKind string

const (
	SourceNone    SourceKind = "none"
	SourceGit     SourceKind = "git"
	SourceArchive SourceKind = "archive"
)

type Project struct {
	Source                      SourceKind
	Number                      string
	ID                          uuid.UUID
	TeamID                      uuid.UUID
	Slug                        string
	Name                        string
	Description                 string
	RepositoryURL               string
	DefaultBranch               string
	RepositoryCredentialID      *uuid.UUID
	DefaultEnvironmentVersionID *uuid.UUID
	ConfigVersion               int
	Status                      Status
	CreatedAt                   time.Time
	UpdatedAt                   time.Time
}

type Quota struct {
	Total   int `json:"total_limit" gorm:"column:total_limit"`
	Daily   int `json:"daily_limit" gorm:"column:daily_limit"`
	Monthly int `json:"monthly_limit" gorm:"column:monthly_limit"`
}

func DefaultQuota() Quota { return Quota{Total: 20, Daily: 3, Monthly: 20} }

var ErrTotalLimit = errors.New("团队工程项目总数已达上限")
var ErrDailyLimit = errors.New("团队今日创建项目数已达上限")
var ErrMonthlyLimit = errors.New("团队本月创建项目数已达上限")
var ErrYearLimit = errors.New("本年度 999 个项目编号已用完")

// Projects created before source selection were always Git projects.
func (p Project) SourceKind() SourceKind {
	if p.Source == "" {
		return SourceGit
	}
	return p.Source
}

func (p Project) Validate() error {
	if p.ID == uuid.Nil || p.TeamID == uuid.Nil || p.Slug == "" || p.Name == "" ||
		p.Status != StatusActive {
		return errors.New("project identity is invalid")
	}
	switch p.SourceKind() {
	case SourceGit:
		if p.RepositoryURL == "" || p.DefaultBranch == "" {
			return errors.New("missing git project source")
		}
	case SourceNone, SourceArchive:
		if p.RepositoryURL != "" || p.DefaultBranch != "" || p.RepositoryCredentialID != nil {
			return errors.New("non-git project cannot reference git")
		}
	default:
		return errors.New("invalid project source")
	}
	if len(p.Slug) > 63 || len(p.Name) > 200 || len(p.Description) > 500 || len(p.RepositoryURL) > 2048 || len(p.DefaultBranch) > 255 {
		return errors.New("project field exceeds its limit")
	}
	if p.ConfigVersion <= 0 || (p.DefaultEnvironmentVersionID != nil && *p.DefaultEnvironmentVersionID == uuid.Nil) || (p.RepositoryCredentialID != nil && *p.RepositoryCredentialID == uuid.Nil) {
		return errors.New("project configuration is invalid")
	}
	if strings.TrimSpace(p.Slug) != p.Slug || strings.TrimSpace(p.Name) != p.Name || strings.TrimSpace(p.RepositoryURL) != p.RepositoryURL {
		return errors.New("project fields are not normalized")
	}
	if p.CreatedAt.IsZero() || p.UpdatedAt.IsZero() || p.CreatedAt.Location() != time.UTC || p.UpdatedAt.Location() != time.UTC {
		return errors.New("project timestamps must be UTC")
	}
	return nil
}
