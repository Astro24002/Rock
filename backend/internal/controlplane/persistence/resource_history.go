package persistence

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"rock/internal/controlplane/resources"
)

type historySetting struct {
	ID                      int `gorm:"primaryKey"`
	resources.HistoryPolicy `gorm:"embedded"`
}

// Keep just the last digest after the last snapshot expires. A relist is not a change.
type resourceHead struct {
	Scope                     string `gorm:"primaryKey"`
	TeamID, NamespaceUID, UID uuid.UUID
	Kind, Digest              string
	RemovedAt                 *time.Time
}

func (r *Repository) HistoryPolicy(ctx context.Context) (resources.HistoryPolicy, error) {
	var s historySetting
	err := r.db.WithContext(ctx).Take(&s, 1).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return resources.HistoryPolicy{Versions: 10, Days: 14, DeletedDays: 7}, nil
	}
	if err == nil && !s.Valid() {
		err = resources.ErrUnavailable
	}
	return s.HistoryPolicy, err
}

func (r *Repository) SetHistoryPolicy(ctx context.Context, actor uuid.UUID, p resources.HistoryPolicy) error {
	if !p.Valid() {
		return resources.ErrKind
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if _, err := NewRepository(tx).FindEffectivePlatformAdmin(ctx, actor, time.Now().UTC()); err != nil {
			return resources.ErrDenied
		}
		return tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&historySetting{1, p}).Error
	})
}

func (r *Repository) historyWrite(ctx context.Context, g resources.Grant, f func(*gorm.DB) error) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var row namespaceGrant
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("namespace=? AND team_id=? AND uid=? AND revision=?", g.Namespace, g.Team, g.UID, g.Revision).Take(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return resources.ErrDenied
		}
		if err != nil {
			return err
		}
		return f(tx)
	})
}

func (r *Repository) Capture(ctx context.Context, g resources.Grant, s resources.Snapshot) error {
	return r.historyWrite(ctx, g, func(tx *gorm.DB) error {
		var head resourceHead
		if err := tx.Where("scope=?", s.Scope).Find(&head).Error; err != nil {
			return err
		}
		if head.Digest == s.Digest && head.RemovedAt == nil {
			return nil
		}
		p, err := NewRepository(tx).HistoryPolicy(ctx)
		if err != nil {
			return err
		}
		head = resourceHead{Scope: s.Scope, TeamID: g.Team, NamespaceUID: g.UID, UID: s.UID, Kind: s.Kind, Digest: s.Digest}
		if err := tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&head).Error; err != nil {
			return err
		}
		if err := tx.Create(&s).Error; err != nil {
			return err
		}
		var cutoff []uint64
		if err := tx.Model(&resources.Snapshot{}).Where("scope=?", s.Scope).Order("id DESC").Offset(p.Versions).Limit(1).Pluck("id", &cutoff).Error; err != nil {
			return err
		}
		if len(cutoff) == 0 {
			return nil
		}
		return tx.Where("scope=? AND id<=?", s.Scope, cutoff[0]).Delete(&resources.Snapshot{}).Error
	})
}

func liveHeads(tx *gorm.DB, g resources.Grant, kind string) *gorm.DB {
	return tx.Model(&resourceHead{}).Where("team_id=? AND namespace_uid=? AND kind=? AND removed_at IS NULL", g.Team, g.UID, kind)
}

func (r *Repository) RemoveObject(ctx context.Context, g resources.Grant, kind string, id uuid.UUID, at time.Time) error {
	return r.historyWrite(ctx, g, func(tx *gorm.DB) error {
		return liveHeads(tx, g, kind).Where("uid=?", id).Update("removed_at", at).Error
	})
}

func (r *Repository) MarkMissing(ctx context.Context, g resources.Grant, kind string, seen map[uuid.UUID]bool, at time.Time) error {
	return r.historyWrite(ctx, g, func(tx *gorm.DB) error {
		var heads []resourceHead
		if err := liveHeads(tx, g, kind).Select("uid", "scope").Find(&heads).Error; err != nil {
			return err
		}
		for _, head := range heads {
			if !seen[head.UID] {
				if err := tx.Model(&head).Update("removed_at", at).Error; err != nil {
					return err
				}
			}
		}
		return nil
	})
}

func (r *Repository) ReadHistory(ctx context.Context, g resources.Grant, kind, name string, uid uuid.UUID, version uint64, now time.Time) (resources.HistoryResult, error) {
	result := resources.HistoryResult{Versions: []resources.Snapshot{}}
	p, err := r.HistoryPolicy(ctx)
	if err != nil {
		return result, err
	}
	scope := resources.HistoryScope(g, kind, name, uid)
	db := r.db.WithContext(ctx)
	var head resourceHead
	if err := db.Where("scope=? AND (removed_at IS NULL OR removed_at>?)", scope, now.AddDate(0, 0, -p.DeletedDays)).Find(&head).Error; err != nil || head.Scope == "" {
		return result, err
	}
	result.DeletedAt = head.RemovedAt
	q := db.Model(&resources.Snapshot{}).Where("scope=? AND observed_at>?", scope, now.AddDate(0, 0, -p.Days)).Order("id DESC").Limit(p.Versions)
	if err := q.Omit("ciphertext").Find(&result.Versions).Error; err != nil {
		return result, err
	}
	if version == 0 {
		return result, nil
	}
	for _, v := range result.Versions {
		if v.ID == version {
			result.Versions = []resources.Snapshot{v}
			err := db.Where("scope=? AND id=?", scope, version).Take(&result.Versions[0]).Error
			return result, err
		}
	}
	return result, resources.ErrChanged
}

func (r *Repository) PruneHistory(ctx context.Context, now time.Time) error {
	p, err := r.HistoryPolicy(ctx)
	if err != nil {
		return err
	}
	db := r.db.WithContext(ctx)
	// Revoked scopes no longer receive deletion events. Retire their heads as well.
	if err := db.Exec(`UPDATE resource_heads SET removed_at=? WHERE removed_at IS NULL AND NOT EXISTS
		(SELECT 1 FROM namespace_grants g WHERE g.uid=resource_heads.namespace_uid AND g.team_id=resource_heads.team_id)`, now).Error; err != nil {
		return err
	}
	if err := db.Where("observed_at<=?", now.AddDate(0, 0, -p.Days)).Delete(&resources.Snapshot{}).Error; err != nil {
		return err
	}
	// A lower policy limit also applies to resources with no further writes.
	if err := db.Exec(`DELETE FROM resource_snapshots WHERE id IN (SELECT id FROM
		(SELECT id, ROW_NUMBER() OVER (PARTITION BY scope ORDER BY id DESC) AS pos FROM resource_snapshots) ranked WHERE pos>?)`, p.Versions).Error; err != nil {
		return err
	}
	return db.Transaction(func(tx *gorm.DB) error {
		cutoff := now.AddDate(0, 0, -p.DeletedDays)
		expired := tx.Model(&resourceHead{}).Select("scope").Where("removed_at<=?", cutoff)
		if err := tx.Where("scope IN (?)", expired).Delete(&resources.Snapshot{}).Error; err != nil {
			return err
		}
		return tx.Where("removed_at<=?", cutoff).Delete(&resourceHead{}).Error
	})
}
