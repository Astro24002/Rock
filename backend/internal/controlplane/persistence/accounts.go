package persistence

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"rock/internal/controlplane/account"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/team"
)

type loginAccountRow struct {
	ProtectedUntil *time.Time
	FailedAttempts int `gorm:"not null;default:0"`
	LockedUntil    *time.Time
	UserID         string    `gorm:"type:char(36);primaryKey"`
	PasswordHash   string    `gorm:"type:varchar(100);not null"`
	Version        int       `gorm:"not null"`
	CreatedAt      time.Time `gorm:"not null"`
	UpdatedAt      time.Time `gorm:"not null"`
	User           userRow   `gorm:"foreignKey:UserID;references:ID;constraint:OnUpdate:RESTRICT,OnDelete:RESTRICT"`
}

func (loginAccountRow) TableName() string { return "login_accounts" }

type browserSessionRow struct {
	Device            string     `gorm:"type:varchar(100);not null;default:''"`
	IP                string     `gorm:"type:varchar(45);not null;default:''"`
	LastActiveAt      *time.Time `gorm:"index:idx_session_activity,priority:2"`
	ID                string     `gorm:"type:char(36);primaryKey"`
	UserID            string     `gorm:"type:char(36);not null;index;index:idx_session_activity,priority:1"`
	TokenHash         []byte     `gorm:"type:binary(32);not null;uniqueIndex"`
	CredentialVersion int        `gorm:"not null"`
	CreatedAt         time.Time  `gorm:"not null"`
	ExpiresAt         time.Time  `gorm:"not null;index"`
	User              userRow    `gorm:"foreignKey:UserID;references:ID;constraint:OnUpdate:RESTRICT,OnDelete:RESTRICT"`
}

func (browserSessionRow) TableName() string { return "browser_sessions" }

func (r *Repository) FindLoginCredential(ctx context.Context, email string) (account.Credential, error) {
	var row loginAccountRow
	err := r.db.WithContext(ctx).Joins("JOIN users ON users.id = login_accounts.user_id").Where("users.email = ?", email).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return account.Credential{}, account.ErrInvalidCredentials
	}
	if err != nil {
		return account.Credential{}, err
	}
	user, err := r.FindUser(ctx, uuid.MustParse(row.UserID))
	return account.Credential{User: user, PasswordHash: row.PasswordHash, Version: row.Version}, err
}

func (r *Repository) CreateLoginUser(ctx context.Context, user identity.User, hash string) error {
	row := userRow{ID: user.ID.String(), Email: user.Email, DisplayName: user.DisplayName, ResourceUsername: user.ResourceUsername, Status: string(user.Status), ProfileVersion: 1, CreatedAt: user.CreatedAt, UpdatedAt: user.UpdatedAt}
	if err := r.db.WithContext(ctx).Create(&row).Error; err != nil {
		message := strings.ToLower(err.Error())
		if (strings.Contains(message, "unique") || strings.Contains(message, "duplicate")) && (strings.Contains(message, "users.email") || strings.Contains(message, "uk_users_email") || strings.Contains(message, "users.resource_username") || strings.Contains(message, "uk_users_resource_username")) {
			return account.ErrEmailExists
		}
		return err
	}
	return r.EnsureLoginAccount(ctx, user.ID, hash, user.CreatedAt)
}

func (r *Repository) SetDefaultTeam(ctx context.Context, userID, teamID uuid.UUID, now time.Time) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var member membershipRow
		err := effectiveMembershipQuery(tx, userID, now).Clauses(clause.Locking{Strength: "UPDATE"}).Where("team_memberships.team_id = ?", teamID.String()).Take(&member).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return team.ErrAccessDenied
		}
		if err != nil {
			return err
		}
		return tx.Model(&userRow{}).Where("id = ?", userID.String()).UpdateColumn("default_membership_id", member.ID).Error
	})
}

// Initialization never resets a password chosen after the first provisioning.
func (r *Repository) EnsureLoginAccount(ctx context.Context, id uuid.UUID, hash string, now time.Time) error {
	return r.db.WithContext(ctx).Clauses(clause.OnConflict{DoNothing: true}).Create(&loginAccountRow{UserID: id.String(), PasswordHash: hash, Version: 1, CreatedAt: now, UpdatedAt: now}).Error
}

func (r *Repository) SaveBrowserSession(ctx context.Context, value account.Session) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockLogin(tx, value.UserID, value.CredentialVersion, value.CreatedAt); err != nil {
			return err
		}
		if err := tx.Where("user_id = ? AND expires_at <= ?", value.UserID.String(), value.CreatedAt).Delete(&browserSessionRow{}).Error; err != nil {
			return err
		}
		return insertSession(ctx, tx, value, "login")
	})
}

func (r *Repository) FindBrowserSession(ctx context.Context, hash [32]byte, now time.Time) (account.Session, error) {
	var result struct {
		Session        browserSessionRow `gorm:"embedded"`
		ProtectedUntil *time.Time
	}
	db := r.db.WithContext(ctx)
	err := db.Model(&browserSessionRow{}).Select("browser_sessions.*, login_accounts.protected_until").Joins("JOIN login_accounts ON login_accounts.user_id = browser_sessions.user_id AND login_accounts.version = browser_sessions.credential_version").
		Joins("JOIN users u ON u.id = browser_sessions.user_id AND u.status = ?", identity.UserStatusActive).
		Where("browser_sessions.token_hash = ? AND browser_sessions.expires_at > ?", hash[:], now).Take(&result).Error
	row := result.Session
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return account.Session{}, account.ErrInvalidSession
	}
	if err != nil {
		return account.Session{}, err
	}
	cutoff := now.Add(-time.Minute)
	if row.LastActiveAt == nil || !row.LastActiveAt.After(cutoff) {
		if err := db.Model(&browserSessionRow{}).Where("id = ? AND (last_active_at IS NULL OR last_active_at <= ?)", row.ID, cutoff).UpdateColumn("last_active_at", now).Error; err != nil {
			return account.Session{}, err
		}
	}
	if result.ProtectedUntil != nil && !result.ProtectedUntil.After(now) {
		result.ProtectedUntil = nil
	}
	return account.Session{ID: uuid.MustParse(row.ID), UserID: uuid.MustParse(row.UserID), Hash: hash, CredentialVersion: row.CredentialVersion, CreatedAt: row.CreatedAt, ExpiresAt: row.ExpiresAt, ProtectedUntil: result.ProtectedUntil}, nil
}

func (r *Repository) DeleteBrowserSession(ctx context.Context, hash [32]byte) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row browserSessionRow
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("token_hash = ?", hash[:]).Take(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := tx.Delete(&row).Error; err != nil {
			return err
		}
		return tx.Create(newAccountEvent(ctx, row.UserID, row.UserID, "logout", "succeeded", time.Now().UTC())).Error
	})
}
func (r *Repository) ChangeLoginPassword(ctx context.Context, id uuid.UUID, version int, hash string, now time.Time) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Model(&loginAccountRow{}).Where("user_id = ? AND version = ?", id.String(), version).Updates(map[string]any{"password_hash": hash, "version": version + 1, "updated_at": now})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return account.ErrInvalidCredentials
		}
		return tx.Where("user_id = ?", id.String()).Delete(&browserSessionRow{}).Error
	})
}

type PlatformOverview struct {
	Users                int64 `json:"users"`
	Teams                int64 `json:"teams"`
	Projects             int64 `json:"projects"`
	Applications         int64 `json:"applications"`
	Environments         int64 `json:"environments"`
	BuildsSucceeded      int64 `json:"builds_succeeded_24h"`
	BuildsFailed         int64 `json:"builds_failed_24h"`
	DeploymentsSucceeded int64 `json:"deployments_succeeded_24h"`
	DeploymentsFailed    int64 `json:"deployments_failed_24h"`
}

func (r *Repository) PlatformOverview(ctx context.Context, now time.Time) (PlatformOverview, error) {
	var totals PlatformOverview
	start := now.Add(-24 * time.Hour)
	// Count terminal states by their last update, including runs started before the window.
	err := r.db.WithContext(ctx).Raw(`
		SELECT
			(SELECT COUNT(*) FROM users) AS users,
			(SELECT COUNT(*) FROM teams WHERE platform_marker IS NULL AND deleted_at IS NULL) AS teams,
			(SELECT COUNT(*) FROM projects) AS projects,
			(SELECT COUNT(*) FROM applications) AS applications,
			(SELECT COUNT(*) FROM team_delivery_environments
			 WHERE deleted_at IS NULL AND status IN ('active','legacy')) AS environments,
			ci.succeeded AS builds_succeeded, ci.failed AS builds_failed,
			deploy.succeeded AS deployments_succeeded, deploy.failed AS deployments_failed
		FROM (
			SELECT COUNT(CASE WHEN status = 'succeeded' THEN 1 END) AS succeeded,
			       COUNT(CASE WHEN status = 'failed' THEN 1 END) AS failed
			FROM project_ci_runs WHERE updated_at > ? AND updated_at <= ?
		) ci CROSS JOIN (
			SELECT COUNT(CASE WHEN status = 'succeeded' THEN 1 END) AS succeeded,
			       COUNT(CASE WHEN status = 'failed' THEN 1 END) AS failed
			FROM deployments WHERE updated_at > ? AND updated_at <= ?
		) deploy`, start, now, start, now).Scan(&totals).Error
	return totals, err
}

type AccountUser struct {
	ProtectedUntil   *time.Time `json:"protected_until,omitempty"`
	Version          int        `json:"version"`
	PlatformAdmin    bool       `json:"platform_admin"`
	LockedUntil      *time.Time `json:"locked_until,omitempty"`
	HasTeam          bool       `json:"has_team"`
	ID               string     `json:"id"`
	Email            string     `json:"email"`
	DisplayName      string     `json:"display_name"`
	ResourceUsername string     `json:"resource_username"`
	Status           string     `json:"status"`
	CanLogin         bool       `json:"can_login"`
}

func (r *Repository) ListAccountUsers(ctx context.Context, query string, offset int, now time.Time) ([]AccountUser, error) {
	return r.FilterAccountUsers(ctx, query, "", "", offset, now)
}

func (r *Repository) FilterAccountUsers(ctx context.Context, query, role, status string, offset int, now time.Time) ([]AccountUser, error) {
	var result []AccountUser
	db := r.accountUsers(ctx, now)
	if status != "" {
		db = db.Where("u.status = ?", status)
	}
	if role != "" {
		db = db.Where("EXISTS (?) = ?", adminBinding(r.db.WithContext(ctx), now).Where("user_id = u.id"), role == "platform_admin")
	}
	if query != "" {
		pattern := "%" + strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(query, "!", "!!"), "%", "!%"), "_", "!_") + "%"
		db = db.Where("u.email LIKE ? ESCAPE '!' OR u.display_name LIKE ? ESCAPE '!'", pattern, pattern)
	}
	err := db.Order("u.created_at, u.id").Offset(offset).Limit(51).Scan(&result).Error
	return result, err
}
func (r *Repository) ListAccountTeams(ctx context.Context) ([]team.Team, error) {
	var rows []teamRow
	if err := r.db.WithContext(ctx).Where("platform_marker IS NULL AND deleted_at IS NULL").Order("created_at, id").Find(&rows).Error; err != nil {
		return nil, err
	}
	result := make([]team.Team, 0, len(rows))
	for _, row := range rows {
		result = append(result, team.Team{ID: uuid.MustParse(row.ID), Slug: row.Slug, Name: row.Name, Note: row.Note, Status: team.TeamStatus(row.Status), ConfigVersion: row.ConfigVersion, CreatedAt: row.CreatedAt, UpdatedAt: row.UpdatedAt})
	}
	return result, nil
}

type AccountMembership struct {
	Roles       []team.Role `json:"roles" gorm:"-"`
	ID          string      `json:"id"`
	UserID      string      `json:"user_id"`
	DisplayName string      `json:"display_name"`
	Email       string      `json:"email"`
	Role        string      `json:"role"`
	Status      string      `json:"status"`
	Version     int         `json:"version"`
	EffectiveAt time.Time   `json:"effective_at"`
	ExpiresAt   *time.Time  `json:"expires_at"`
}

func (r *Repository) ListAccountMemberships(ctx context.Context, teamID uuid.UUID) ([]AccountMembership, error) {
	var result []AccountMembership
	err := r.db.WithContext(ctx).Table("team_memberships m").Select("m.id, m.user_id, u.display_name, u.email, m.role, m.status, m.version, m.effective_at, m.expires_at").Joins("JOIN users u ON u.id = m.user_id").Joins("JOIN teams t ON t.id = m.team_id AND t.platform_marker IS NULL AND t.deleted_at IS NULL").Where("m.team_id = ?", teamID.String()).Order("m.created_at DESC, m.id").Scan(&result).Error
	for i := range result {
		roles := team.Role(result[i].Role)
		if !roles.Valid() {
			return nil, team.ErrAccessDenied
		}
		result[i].Roles = roles.List()
		result[i].Role = string(result[i].Roles[0])
	}
	return result, err
}

func (r *Repository) SetMembershipRoles(ctx context.Context, id uuid.UUID, version int, roles team.Role, at time.Time) error {
	if !roles.Valid() {
		return team.ErrAccessDenied
	}
	result := r.db.WithContext(ctx).Model(&membershipRow{}).Where("id=? AND version=? AND status='active'", id.String(), version).Updates(map[string]any{"role": string(roles), "version": version + 1, "updated_at": at})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrMembershipVersionConflict
	}
	return nil
}

// FindTeamInvitee exposes only the exact account requested by a team administrator.
func (r *Repository) FindTeamInvitee(ctx context.Context, email string) (AccountUser, error) {
	var result AccountUser
	err := r.db.WithContext(ctx).Table("users").Select("users.id, users.email, users.display_name, users.resource_username, users.status, login_accounts.user_id IS NOT NULL AS can_login").Joins("JOIN login_accounts ON login_accounts.user_id = users.id").Where("users.email = ? AND users.status = ?", email, "active").Take(&result).Error
	return result, err
}
