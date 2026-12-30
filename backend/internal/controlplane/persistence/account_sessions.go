package persistence

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"rock/internal/controlplane/account"
)

var _ account.LoginStore = (*Repository)(nil)

func (r *Repository) RecordLoginAttempt(ctx context.Context, id uuid.UUID, version int, valid bool, p account.SecurityPolicy, now time.Time) error {
	denied := !valid
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if id != uuid.Nil {
			var row loginAccountRow
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("user_id = ?", id.String()).Take(&row).Error; err != nil {
				return err
			}
			switch {
			case row.Version != version || row.LockedUntil != nil && row.LockedUntil.After(now):
				denied = true
			default:
				attempts := 0
				var until *time.Time
				if !valid {
					attempts = row.FailedAttempts + 1
					if attempts >= p.MaxFailedAttempts {
						end := now.Add(time.Duration(p.LockoutMinutes) * time.Minute)
						until = &end
						attempts = 0
					}
				}
				if attempts != row.FailedAttempts || row.LockedUntil != nil || until != nil {
					if err := tx.Model(&row).UpdateColumns(map[string]any{"failed_attempts": attempts, "locked_until": until}).Error; err != nil {
						return err
					}
				}
			}
		}
		if denied {
			return tx.Create(newAccountEvent(ctx, id.String(), id.String(), "login", "failed", now)).Error
		}
		return nil
	})
	if err != nil {
		return err
	}
	if denied {
		return account.ErrInvalidCredentials
	}
	return nil
}

func lockLogin(tx *gorm.DB, id uuid.UUID, version int, now time.Time) error {
	var row loginAccountRow
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Joins("JOIN users u ON u.id = login_accounts.user_id AND u.status = 'active'").
		Where("login_accounts.user_id = ? AND login_accounts.version = ? AND (locked_until IS NULL OR locked_until <= ?)", id.String(), version, now).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return account.ErrInvalidCredentials
	}
	return err
}

func insertSession(ctx context.Context, tx *gorm.DB, value account.Session, action string) error {
	client := account.ClientFrom(ctx)
	row := browserSessionRow{ID: value.ID.String(), UserID: value.UserID.String(), TokenHash: value.Hash[:], CredentialVersion: value.CredentialVersion, CreatedAt: value.CreatedAt, ExpiresAt: value.ExpiresAt, Device: client.Device, IP: client.IP, LastActiveAt: &value.CreatedAt}
	if err := tx.Create(&row).Error; err != nil {
		return err
	}
	return tx.Create(newAccountEvent(ctx, row.UserID, row.UserID, action, "succeeded", value.CreatedAt)).Error
}

func (r *Repository) RotatePassword(ctx context.Context, next account.Session, hash string, current *[32]byte) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		id := next.UserID.String()
		if err := lockLogin(tx, next.UserID, next.CredentialVersion-1, next.CreatedAt); err != nil {
			return err
		}
		if current != nil {
			if _, err := lockBrowserSession(tx, id, *current, next.CreatedAt); err != nil {
				return err
			}
		}
		updates := map[string]any{"password_hash": hash, "version": next.CredentialVersion, "failed_attempts": 0, "locked_until": nil, "updated_at": next.CreatedAt}
		if current == nil {
			// Only a completed initial-password challenge starts a new window.
			updates["protected_until"] = next.CreatedAt.Add(account.ProtectionPeriod)
		}
		if err := tx.Model(&loginAccountRow{}).Where("user_id = ?", id).Updates(updates).Error; err != nil {
			return err
		}
		if err := tx.Where("user_id = ?", id).Delete(&browserSessionRow{}).Error; err != nil {
			return err
		}
		if current == nil {
			if err := tx.Create(newAccountEvent(ctx, id, id, "password.change", "succeeded", next.CreatedAt)).Error; err != nil {
				return err
			}
			return insertSession(ctx, tx, next, "login")
		}
		return insertSession(ctx, tx, next, "password.change")
	})
}

type AccountDevice struct {
	ID           string    `json:"id"`
	Current      bool      `json:"current" gorm:"column:is_current"`
	Device       string    `json:"device"`
	IP           string    `json:"ip"`
	CreatedAt    time.Time `json:"created_at"`
	LastActiveAt time.Time `json:"last_active_at"`
	ExpiresAt    time.Time `json:"expires_at"`
}

func (r *Repository) AccountDevices(ctx context.Context, id uuid.UUID, hash [32]byte, now time.Time) ([]AccountDevice, error) {
	result := []AccountDevice{}
	err := r.db.WithContext(ctx).Table("browser_sessions s").Select("s.id,s.device,s.ip,s.created_at,s.last_active_at,s.expires_at,s.token_hash = ? AS is_current", hash[:]).
		Joins("JOIN login_accounts l ON l.user_id=s.user_id AND l.version=s.credential_version").Where("s.user_id=? AND s.expires_at>?", id.String(), now).Order("s.last_active_at DESC,s.id").Scan(&result).Error
	if err != nil {
		return nil, err
	}
	current := false
	for i := range result {
		if result[i].LastActiveAt.IsZero() {
			result[i].LastActiveAt = result[i].CreatedAt
		}
		current = current || result[i].Current
	}
	if !current {
		return nil, account.ErrInvalidSession
	}
	return result, nil
}

func lockBrowserSession(tx *gorm.DB, user string, hash [32]byte, now time.Time) (string, error) {
	var current browserSessionRow
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("user_id=? AND token_hash=? AND expires_at>?", user, hash[:], now).Take(&current).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return "", account.ErrInvalidSession
	}
	return current.ID, err
}

func (r *Repository) RevokeAccountDevices(ctx context.Context, user uuid.UUID, hash [32]byte, target uuid.UUID, key string, now time.Time) (bool, error) {
	id := user.String()
	action := "session.revoke"
	if target == uuid.Nil {
		action = "session.revoke_others"
	}
	event := accountCommand(ctx, id, id, action, key, target.String(), now)
	var loggedOut bool
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var credential loginAccountRow
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("user_id=?", id).Take(&credential).Error; err != nil {
			return err
		}
		current, err := lockBrowserSession(tx, id, hash, now)
		if err != nil {
			return err
		}
		if found, err := replayAccountCommand(tx, event); found || err != nil {
			return err
		}
		q := tx.Where("user_id=? AND expires_at>?", id, now)
		if target == uuid.Nil {
			q = q.Where("id<>?", current)
		} else {
			q = q.Where("id=?", target.String())
			loggedOut = current == target.String()
		}
		result := q.Delete(&browserSessionRow{})
		if result.Error != nil {
			return result.Error
		}
		if target != uuid.Nil && result.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		return tx.Create(event).Error
	})
	return loggedOut, err
}
