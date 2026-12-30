package persistence

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"rock/internal/controlplane/account"
	"rock/internal/controlplane/team"
)

var (
	ErrLastAdmin      = errors.New("at least one active platform administrator is required")
	ErrSelfDisable    = errors.New("cannot disable own account")
	ErrAccountVersion = errors.New("account version changed")
)

type accountAdminGuard struct {
	ID int `gorm:"primaryKey;autoIncrement:false"`
}

type accountEvent struct {
	ID          string    `gorm:"type:char(36);primaryKey" json:"id"`
	ActorID     string    `gorm:"type:char(36);not null;uniqueIndex:uk_account_command;index:idx_account_events_actor" json:"actor_id"`
	UserID      string    `gorm:"type:char(36);not null;index:idx_account_events_user" json:"user_id"`
	Action      string    `gorm:"type:varchar(40);not null;index:idx_account_events_action" json:"action"`
	Result      string    `gorm:"type:varchar(20);not null" json:"result"`
	IP          string    `gorm:"type:varchar(45);not null" json:"ip"`
	Device      string    `gorm:"type:varchar(100);not null" json:"device"`
	RequestID   string    `gorm:"type:varchar(255);not null" json:"request_id"`
	CreatedAt   time.Time `gorm:"not null;index:idx_account_events_user;index:idx_account_events_actor;index:idx_account_events_action" json:"created_at"`
	KeyHash     []byte    `gorm:"type:binary(32);uniqueIndex:uk_account_command" json:"-"`
	CommandHash []byte    `gorm:"type:binary(32)" json:"-"`
	Version     int       `gorm:"not null;default:0" json:"version,omitempty"`
}

func newAccountEvent(ctx context.Context, actor, user, action, result string, now time.Time) *accountEvent {
	client := account.ClientFrom(ctx)
	if id, err := uuid.Parse(client.RequestID); err != nil || id.String() != client.RequestID || id == uuid.Nil {
		client.RequestID = uuid.NewString()
	}
	return &accountEvent{ID: uuid.NewString(), ActorID: actor, UserID: user, Action: action, Result: result, IP: client.IP, Device: client.Device, RequestID: client.RequestID, CreatedAt: now}
}

func (r *Repository) AccountCreated(ctx context.Context, actor, user uuid.UUID, now time.Time) error {
	event := newAccountEvent(ctx, actor.String(), user.String(), "user.create", "succeeded", now)
	event.ID = user.String()
	event.Version = 1
	return r.db.WithContext(ctx).Create(event).Error
}

func (r *Repository) CheckAccountCreation(ctx context.Context, actor, teamID uuid.UUID, now time.Time) error {
	db := r.db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"})
	var binding platformRoleBindingRow
	err := db.Joins("JOIN users u ON u.id=platform_role_bindings.user_id AND u.status='active'").
		Where("user_id=? AND role='platform_admin' AND scope='platform' AND platform_role_bindings.status='active' AND effective_at<=? AND (expires_at IS NULL OR expires_at>?)", actor.String(), now, now).Take(&binding).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return team.ErrPlatformRoleRequired
	}
	if err != nil || teamID == uuid.Nil {
		return err
	}
	var row teamRow
	err = r.db.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=? AND platform_marker IS NULL AND deleted_at IS NULL AND status='active'", teamID.String()).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return account.ErrInvalidInput
	}
	return err
}

func accountCommand(ctx context.Context, actor, user, action, key, input string, now time.Time) *accountEvent {
	event := newAccountEvent(ctx, actor, user, action, "succeeded", now)
	k := sha256.Sum256([]byte(key))
	digest := sha256.Sum256([]byte(action + "\x00" + user + "\x00" + input))
	event.KeyHash, event.CommandHash = k[:], digest[:]
	return event
}

func replayAccountCommand(tx *gorm.DB, event *accountEvent) (bool, error) {
	var existing accountEvent
	err := tx.Where("actor_id = ? AND key_hash = ?", event.ActorID, event.KeyHash).Take(&existing).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !bytes.Equal(existing.CommandHash, event.CommandHash) {
		return false, ErrOperationIdempotencyConflict
	}
	*event = existing
	return true, nil
}

func adminBinding(db *gorm.DB, now time.Time) *gorm.DB {
	return db.Model(&platformRoleBindingRow{}).Where("role='platform_admin' AND scope='platform' AND status='active' AND effective_at<=? AND (expires_at IS NULL OR expires_at>?)", now, now)
}

func (r *Repository) accountUsers(ctx context.Context, now time.Time) *gorm.DB {
	active := activeMemberships(r.db.WithContext(ctx), now).Where("team_memberships.user_id = u.id")
	admin := adminBinding(r.db.WithContext(ctx), now).Where("user_id = u.id")
	return r.db.WithContext(ctx).Table("users u").Select(`u.id,u.email,u.display_name,u.resource_username,u.status,u.profile_version AS version,
 l.user_id IS NOT NULL AND u.status='active' AND (l.locked_until IS NULL OR l.locked_until<=?) AS can_login,
 l.locked_until,l.protected_until,EXISTS (?) AS has_team,EXISTS (?) AS platform_admin`, now, active, admin).Joins("LEFT JOIN login_accounts l ON l.user_id = u.id")
}

type AccountTeam struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
	Role   string `json:"role"`
}

type AccountDetail struct {
	AccountUser       `gorm:"embedded"`
	MinPasswordLength int            `json:"min_password_length" gorm:"-"`
	Teams             []AccountTeam  `json:"teams" gorm:"-"`
	Logins            []accountEvent `json:"logins" gorm:"-"`
	Events            []accountEvent `json:"events" gorm:"-"`
}

func (r *Repository) AccountDetail(ctx context.Context, id uuid.UUID, now time.Time) (AccountDetail, error) {
	var detail AccountDetail
	if err := r.accountUsers(ctx, now).Where("u.id=?", id.String()).Take(&detail.AccountUser).Error; err != nil {
		return detail, err
	}
	policy, err := account.Security(ctx, r)
	if err != nil {
		return detail, err
	}
	detail.MinPasswordLength = policy.MinPasswordLength
	retention, err := r.RetentionSettings(ctx)
	if err != nil {
		return detail, err
	}
	db := r.db.WithContext(ctx)
	err = db.Table("team_memberships m").Select("t.id,t.name,t.status,m.role").Joins("JOIN teams t ON t.id=m.team_id AND t.platform_marker IS NULL AND t.deleted_at IS NULL").
		Where("m.user_id=? AND m.status='active' AND m.effective_at<=? AND (m.expires_at IS NULL OR m.expires_at>?)", id.String(), now, now).Order("t.name,t.id").Find(&detail.Teams).Error
	if err != nil {
		return detail, err
	}
	if err := db.Omit("KeyHash", "CommandHash").Where("user_id=? AND action='login' AND created_at>=?", id.String(), now.AddDate(0, 0, -retention.LoginDays)).Order("created_at DESC,id DESC").Limit(5).Find(&detail.Logins).Error; err != nil {
		return detail, err
	}
	err = db.Omit("KeyHash", "CommandHash").Where("(user_id=? OR actor_id=?) AND action<>'login' AND created_at>=?", id.String(), id.String(), now.AddDate(0, 0, -retention.AuditDays)).Order("created_at DESC,id DESC").Limit(5).Find(&detail.Events).Error
	return detail, err
}

type AccountUpdate struct {
	ExpectedVersion int     `json:"expected_version"`
	DisplayName     *string `json:"display_name,omitempty"`
	Status          *string `json:"status,omitempty"`
	PlatformAdmin   *bool   `json:"platform_admin,omitempty"`
}

type AccountResult struct {
	OperationID string `json:"operation_id"`
	Version     int    `json:"version"`
}

// All administrator changes acquire this same row before the first snapshot
// read. InnoDB's repeatable-read snapshot must not precede the lock wait.
func lockAccountAdmins(tx *gorm.DB) error {
	guard := accountAdminGuard{ID: 1}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&guard).Error; err != nil {
		return err
	}
	return tx.Clauses(clause.Locking{Strength: "UPDATE"}).Take(&guard).Error
}

func (r *Repository) UpdateAccount(ctx context.Context, actor, target uuid.UUID, key, action string, patch AccountUpdate, now time.Time) (AccountResult, error) {
	if patch.ExpectedVersion < 1 || key == "" {
		return AccountResult{}, account.ErrInvalidInput
	}
	data, err := json.Marshal(patch)
	if err != nil {
		return AccountResult{}, err
	}
	event := accountCommand(ctx, actor.String(), target.String(), action, key, string(data)+"\x00", now)
	event.Version = patch.ExpectedVersion + 1
	for attempt := 0; attempt < 5; attempt++ {
		err = r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := lockAccountAdmins(tx); err != nil {
				return err
			}
			if _, err := NewRepository(tx).FindEffectivePlatformAdmin(ctx, actor, now); err != nil {
				return err
			}
			if found, err := replayAccountCommand(tx, event); found || err != nil {
				return err
			}
			var user userRow
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=?", target.String()).Take(&user).Error; err != nil {
				return err
			}
			if user.ProfileVersion != patch.ExpectedVersion {
				return ErrAccountVersion
			}
			var passwordHash string
			switch action {
			case "user.update":
				if patch.Status != nil {
					if *patch.Status != "active" && *patch.Status != "disabled" {
						return account.ErrInvalidInput
					}
					if *patch.Status == "disabled" && actor == target {
						return ErrSelfDisable
					}
					user.Status = *patch.Status
				}
				if patch.DisplayName != nil {
					user.DisplayName = *patch.DisplayName
				}
				if patch.PlatformAdmin != nil {
					if err := setAccountAdmin(tx, user.ID, *patch.PlatformAdmin, event.ID, now); err != nil {
						return err
					}
				}
			case "user.reset_password":
				passwordHash = account.DefaultInitialHash
			case "user.end_protection":
				if actor == target || user.Status != "active" {
					return account.ErrInvalidInput
				}
				var operator loginAccountRow
				err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("user_id", "protected_until").
					Where("user_id=?", actor.String()).Take(&operator).Error
				if err != nil {
					return err
				}
				if operator.ProtectedUntil != nil && operator.ProtectedUntil.After(now) {
					return team.ErrPlatformRoleRequired
				}
				if err := endProtection(tx, user.ID, now); err != nil {
					return err
				}
			case "user.revoke_sessions":
			default:
				return account.ErrInvalidInput
			}
			if err := tx.Model(&user).Updates(map[string]any{"profile_version": event.Version, "display_name": user.DisplayName, "status": user.Status, "updated_at": now}).Error; err != nil {
				return err
			}
			if patch.Status != nil || patch.PlatformAdmin != nil {
				var n int64
				if err := tx.Model(&userRow{}).Where("status='active' AND id IN (?)", adminBinding(tx, now).Select("user_id")).Count(&n).Error; err != nil {
					return err
				}
				if n == 0 {
					return ErrLastAdmin
				}
			}
			if user.Status != "active" || action == "user.reset_password" || action == "user.revoke_sessions" {
				if err := invalidateLogins(tx, user.ID, passwordHash, now); err != nil {
					return err
				}
			}
			return tx.Create(event).Error
		})
		if !isRetryableTransactionError(err) {
			break
		}
		time.Sleep(time.Duration(attempt+1) * 5 * time.Millisecond)
	}
	if err != nil {
		return AccountResult{}, err
	}
	return AccountResult{OperationID: event.ID, Version: event.Version}, nil
}

func endProtection(tx *gorm.DB, id string, now time.Time) error {
	result := tx.Model(&loginAccountRow{}).Where("user_id = ? AND protected_until > ?", id, now).
		Updates(map[string]any{"protected_until": nil, "updated_at": now})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrAccountVersion
	}
	return nil
}

// UnlockInitialAdmin is local to the server CLI. It cannot reset a password,
// bypass the initial challenge, grant a role, or clear a failed-login lock.
func (r *Repository) UnlockInitialAdmin(ctx context.Context, now time.Time) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockAccountAdmins(tx); err != nil {
			return err
		}
		var user userRow
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("email=? AND resource_username=? AND status='active' AND id IN (?)", account.DefaultAdminEmail, "admin", adminBinding(tx, now).Select("user_id")).
			Take(&user).Error; err != nil {
			return err
		}
		if err := endProtection(tx, user.ID, now); err != nil {
			return err
		}
		if err := tx.Model(&user).Updates(map[string]any{"profile_version": gorm.Expr("profile_version+1"), "updated_at": now}).Error; err != nil {
			return err
		}
		return tx.Create(newAccountEvent(ctx, user.ID, user.ID, "user.admin_unlock", "succeeded", now)).Error
	})
}

func setAccountAdmin(tx *gorm.DB, id string, grant bool, operationID string, now time.Time) error {
	if !grant {
		return tx.Model(&platformRoleBindingRow{}).Where("user_id=? AND role='platform_admin' AND scope='platform' AND status='active'", id).
			Updates(map[string]any{"status": "revoked", "version": gorm.Expr("version+1"), "updated_at": now}).Error
	}
	var n int64
	if err := adminBinding(tx, now).Where("user_id=?", id).Count(&n).Error; err != nil || n > 0 {
		return err
	}
	return tx.Create(&platformRoleBindingRow{ID: uuid.NewString(), UserID: id, Role: string(team.PlatformRoleAdmin), Scope: "platform", EffectiveAt: now, GrantReference: operationID, Status: "active", Version: 1, CreatedAt: now, UpdatedAt: now}).Error
}

func invalidateLogins(tx *gorm.DB, id, passwordHash string, now time.Time) error {
	// Bumping the generation invalidates pending challenge proofs, too.
	updates := map[string]any{"version": gorm.Expr("version+1"), "updated_at": now}
	if passwordHash != "" {
		updates["password_hash"] = passwordHash
		updates["protected_until"] = nil
		updates["locked_until"] = nil
		updates["failed_attempts"] = 0
	}
	result := tx.Model(&loginAccountRow{}).Where("user_id=?", id).Updates(updates)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 && passwordHash != "" {
		if err := tx.Create(&loginAccountRow{UserID: id, PasswordHash: passwordHash, Version: 1, CreatedAt: now, UpdatedAt: now}).Error; err != nil {
			return err
		}
	}
	return tx.Where("user_id=?", id).Delete(&browserSessionRow{}).Error
}
