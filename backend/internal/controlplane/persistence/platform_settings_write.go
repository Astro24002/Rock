package persistence

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"reflect"
	"time"

	"github.com/google/uuid"
	"golang.org/x/image/webp"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// A missing upload preserves the current image. An empty upload deletes it.
type GeneralUpdate struct {
	GeneralPolicy
	LogoPNG    *string `json:"logo_upload,omitempty"`
	FaviconPNG *string `json:"favicon_upload,omitempty"`
}

type SettingReceipt struct {
	OperationID string `json:"operation_id"`
	Version     uint64 `json:"version"`
}

func reencodeBrand(kind string, raw []byte) (brandImage, error) {
	limit, edge := 512<<10, 1024
	if kind == "favicon" {
		limit, edge = 128<<10, 256
	}
	if len(raw) > limit {
		return brandImage{}, ErrInvalidSetting
	}
	config, decode := png.DecodeConfig, png.Decode
	if bytes.HasPrefix(raw, []byte("RIFF")) {
		config, decode = webp.DecodeConfig, webp.Decode
	}
	c, err := config(bytes.NewReader(raw))
	if err != nil || c.Width < 1 || c.Height < 1 || c.Width > edge || c.Height > edge {
		return brandImage{}, ErrInvalidSetting
	}
	im, err := decode(bytes.NewReader(raw))
	if err != nil || im.Bounds().Size() != image.Pt(c.Width, c.Height) {
		return brandImage{}, ErrInvalidSetting
	}
	var out bytes.Buffer
	if png.Encode(&out, im) != nil || out.Len() > 2<<20 {
		return brandImage{}, ErrInvalidSetting
	}
	return brandImage{Kind: kind, Width: c.Width, Height: c.Height, Content: out.Bytes()}, nil
}

func (g GeneralSettings) auditFields() map[string]int {
	q := g.ProjectDefaults
	flag := func(v bool) int {
		if v {
			return 1
		}
		return 0
	}
	return map[string]int{"total_limit": q.Total, "daily_limit": q.Daily, "monthly_limit": q.Monthly, "logo": flag(g.Logo), "favicon": flag(g.Favicon), "announcement_enabled": flag(g.Announcement.Enabled), "announcement_version": int(g.AnnouncementVersion)}
}

func (s SecuritySettings) auditFields() map[string]int {
	return map[string]int{"session_hours": s.SessionHours, "min_password_length": s.MinPasswordLength, "max_failed_attempts": s.MaxFailedAttempts, "lockout_minutes": s.LockoutMinutes}
}

func (p RetentionPolicy) auditFields() map[string]int {
	return map[string]int{"login_days": p.LoginDays, "audit_days": p.AuditDays}
}

func (r *Repository) UpdateGeneral(ctx context.Context, actor uuid.UUID, key string, expected uint64, in GeneralUpdate) (SettingReceipt, error) {
	next := GeneralSettings{GeneralPolicy: in.GeneralPolicy}
	if !next.valid() {
		return SettingReceipt{}, ErrInvalidSetting
	}
	images := map[string]brandImage{}
	for kind, upload := range map[string]*string{"logo": in.LogoPNG, "favicon": in.FaviconPNG} {
		if upload == nil {
			continue
		}
		if *upload == "" {
			images[kind] = brandImage{Kind: kind}
			continue
		}
		raw, err := base64.StdEncoding.DecodeString(*upload)
		if err != nil {
			return SettingReceipt{}, ErrInvalidSetting
		}
		img, err := reencodeBrand(kind, raw)
		if err != nil {
			return SettingReceipt{}, err
		}
		images[kind] = img
	}
	return saveSetting(ctx, r, actor, key, expected, "general", in, (*Repository).GeneralSettings, func(tx *gorm.DB, old GeneralSettings) (GeneralSettings, error) {
		next.Logo, next.Favicon = old.Logo, old.Favicon
		next.AnnouncementVersion = old.AnnouncementVersion
		if !reflect.DeepEqual(old.Announcement, next.Announcement) {
			next.AnnouncementVersion++
		}
		for kind, img := range images {
			var err error
			if img.Content == nil {
				err = tx.Delete(&img).Error
			} else {
				err = tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&img).Error
			}
			if err != nil {
				return next, err
			}
			if kind == "logo" {
				next.Logo = img.Content != nil
			} else {
				next.Favicon = img.Content != nil
			}
		}
		return next, nil
	})
}

func (r *Repository) UpdateSecurity(ctx context.Context, actor uuid.UUID, key string, expected uint64, in SecuritySettings) (SettingReceipt, error) {
	return saveSetting(ctx, r, actor, key, expected, "security", in, (*Repository).SecuritySettings, func(tx *gorm.DB, old SecuritySettings) (SecuritySettings, error) {
		if in.valid() && in.SessionHours < old.SessionHours {
			cap := time.Now().UTC().Add(time.Duration(in.SessionHours) * time.Hour)
			return in, tx.Model(&browserSessionRow{}).Where("expires_at > ?", cap).UpdateColumn("expires_at", cap).Error
		}
		return in, nil
	})
}

func (r *Repository) UpdateRetention(ctx context.Context, actor uuid.UUID, key string, expected uint64, in RetentionPolicy) (SettingReceipt, error) {
	return saveSetting(ctx, r, actor, key, expected, "retention", in, (*Repository).VersionedRetention, func(*gorm.DB, RetentionPolicy) (RetentionPolicy, error) { return in, nil })
}

type settingPolicy interface {
	valid() bool
	auditFields() map[string]int
}

// Serialize first writes as well as updates. Recheck the binding under lock and
// replay only the operation metadata, never a previous configuration or upload.
func saveSetting[T settingPolicy](ctx context.Context, r *Repository, actor uuid.UUID, key string, expected uint64, section string, input any, read func(*Repository, context.Context) (T, uint64, error), apply func(*gorm.DB, T) (T, error)) (SettingReceipt, error) {
	var result SettingReceipt
	if key == "" || expected == 0 {
		return result, ErrInvalidSetting
	}
	canonical, err := json.Marshal([]any{expected, input})
	if err != nil {
		return result, ErrInvalidSetting
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(canonical))
	lookup := platformSettingChange{ActorID: actor.String(), Section: section, KeyHash: fmt.Sprintf("%x", sha256.Sum256([]byte(key)))}
	err = r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		lock := clause.Locking{Strength: "UPDATE"}
		locked := NewRepository(tx.Clauses(lock))
		if _, err := locked.FindEffectivePlatformAdmin(ctx, actor, time.Now().UTC()); err != nil {
			return err
		}
		var prev platformSettingChange
		if err := tx.Clauses(lock).Where(&lookup).Find(&prev).Error; err != nil {
			return err
		}
		if prev.OperationID != "" {
			if prev.BodyHash != digest {
				return ErrSettingConflict
			}
			result = SettingReceipt{prev.OperationID, prev.Version}
			return nil
		}
		old, version, err := read(locked, ctx)
		if err != nil {
			return err
		}
		if version != expected {
			return ErrSettingConflict
		}
		next, err := apply(tx, old)
		if err != nil {
			return err
		}
		if !next.valid() {
			return ErrInvalidSetting
		}
		data, err := json.Marshal(next)
		if err != nil {
			return ErrInvalidSetting
		}
		row := platformSetting{Section: section, Version: version + 1, Payload: string(data), UpdatedAt: time.Now().UTC()}
		var write *gorm.DB
		if version == 1 {
			write = tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row)
		} else {
			write = tx.Where("version=?", version).Model(&row).Updates(&row)
		}
		if write.Error != nil {
			return write.Error
		}
		if write.RowsAffected != 1 {
			return ErrSettingConflict
		}
		id := uuid.New()
		lookup.OperationID, lookup.BodyHash, lookup.Version = id.String(), digest, row.Version
		if err := tx.Create(&lookup).Error; err != nil {
			return err
		}
		result = SettingReceipt{id.String(), row.Version}
		before, after := old.auditFields(), next.auditFields()
		before["version"], after["version"] = int(version), int(row.Version)
		return NewRepository(tx).AppendPlatformAudit(ctx, PlatformAuditWrite{ActorID: actor, OperationID: id, Action: "settings." + section, Before: before, After: after})
	})
	return result, err
}
