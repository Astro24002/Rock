package persistence

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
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
		old, err := NewRepository(tx.Clauses(clause.Locking{Strength: "UPDATE"})).HistoryPolicy(ctx)
		if err != nil {
			return err
		}
		if err := tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&historySetting{1, p}).Error; err != nil {
			return err
		}
		fields := func(v resources.HistoryPolicy) map[string]int {
			return map[string]int{"versions": v.Versions, "days": v.Days, "deleted_days": v.DeletedDays}
		}
		return NewRepository(tx).AppendPlatformAudit(ctx, PlatformAuditWrite{ActorID: actor, Action: "settings.resource_history", Before: fields(old), After: fields(p)})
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
	deletedCutoff := now.AddDate(0, 0, -p.DeletedDays)
	if err := db.Where("scope=?", scope).Find(&head).Error; err != nil || head.RemovedAt != nil && !head.RemovedAt.After(deletedCutoff) {
		return result, err
	}
	result.DeletedAt = head.RemovedAt
	since := now.AddDate(0, 0, -p.Days)
	q := db.Model(&resources.Snapshot{}).Where("scope=? AND observed_at>?", scope, since).Order("id DESC").Limit(p.Versions)
	if err := q.Omit("ciphertext").Find(&result.Versions).Error; err != nil {
		return result, err
	}
	if version == 0 {
		// Without a head we cannot distinguish an unobserved edit from an expired deletion.
		if head.Scope == "" {
			since = deletedCutoff
		}
		if err := attachEdits(db, g, kind, name, uid, since, p.Versions, &result); err != nil {
			return result, err
		}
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

func (r *Repository) SnapshotPayload(ctx context.Context, scope string, id uint64) ([]byte, error) {
	var s resources.Snapshot
	err := r.db.WithContext(ctx).Select("ciphertext").Where("scope=? AND id=?", scope, id).Take(&s).Error
	return s.Ciphertext, err
}

func attachEdits(db *gorm.DB, g resources.Grant, kind, name string, uid uuid.UUID, since time.Time, limit int, result *resources.HistoryResult) error {
	label := map[string]string{"deployments": "Deployment", "services": "Service", "ingresses": "Ingress"}[kind]
	if label == "" {
		return nil
	}
	var rows []struct {
		Items, ActorID, DisplayName string
		UpdatedAt                   time.Time
	}
	// Use the team/time index and narrow to this UID before parsing the safe receipt.
	err := db.Table("resource_submissions AS s").Select("s.items,s.actor_id,s.updated_at,u.display_name").Joins("LEFT JOIN users AS u ON u.id=s.actor_id").
		Where("s.team_id=? AND s.namespace_uid=? AND s.namespace=? AND s.status='updated'", g.Team, g.UID, g.Namespace).
		Where("s.created_at>? AND s.updated_at>? AND s.items LIKE ?", since.Add(-5*time.Minute), since, `%"uid":"`+uid.String()+`"%`).
		Order("s.updated_at DESC").Limit(limit).Scan(&rows).Error
	if err != nil {
		return err
	}
	observed := make(map[string]*resources.Snapshot)
	for i := range result.Versions {
		s := &result.Versions[i]
		observed[s.ResourceVersion] = s
	}
	for _, row := range rows {
		var items []resources.EditReceipt
		if json.Unmarshal([]byte(row.Items), &items) != nil || len(items) != 1 {
			continue
		}
		r := items[0]
		if r.Action != "edit" || r.Kind != label || r.Name != name || r.UID != uid.String() || r.AfterVersion == "" {
			continue
		}
		actor := row.DisplayName
		if actor == "" {
			actor = row.ActorID
		}
		edit := resources.HistoryEdit{Actor: actor, At: row.UpdatedAt, Version: r.AfterVersion, Fields: r.Fields, Managers: r.Managers}
		if s := observed[r.AfterVersion]; s != nil {
			s.Edit = &edit
		} else if len(result.Versions) < limit || row.UpdatedAt.After(result.Versions[limit-1].ObservedAt) {
			result.Unobserved = append(result.Unobserved, edit)
		}
	}
	return nil
}

func (r *Repository) PruneHistory(ctx context.Context, now time.Time) error {
	p, err := r.HistoryPolicy(ctx)
	if err != nil {
		return err
	}
	db := r.db.WithContext(ctx)
	// Page by immutable scope. Each resource has at most 50 versions. Keep the
	// head locked through deletion so a concurrent relist cannot lose a new head.
	const batch = 64
	var last string
	var snapshots, heads int64
	for {
		var scopes []string
		err := db.Transaction(func(tx *gorm.DB) error {
			if err := tx.Model(&resourceHead{}).Clauses(clause.Locking{Strength: "UPDATE"}).Where("scope > ?", last).Order("scope").Limit(batch).Pluck("scope", &scopes).Error; err != nil || len(scopes) == 0 {
				return err
			}
			// Revoked scopes no longer receive deletion events.
			if err := tx.Exec(`UPDATE resource_heads SET removed_at=? WHERE scope IN ? AND removed_at IS NULL AND NOT EXISTS
				(SELECT 1 FROM namespace_grants g WHERE g.uid=resource_heads.namespace_uid AND g.team_id=resource_heads.team_id)`, now, scopes).Error; err != nil {
				return err
			}
			cutoff := now.AddDate(0, 0, -p.DeletedDays)
			deleted := tx.Exec(`DELETE FROM resource_snapshots WHERE scope IN ? AND (
				observed_at<=? OR scope IN (SELECT scope FROM resource_heads WHERE scope IN ? AND removed_at<=?) OR
				id IN (SELECT id FROM (SELECT id, ROW_NUMBER() OVER (PARTITION BY scope ORDER BY id DESC) AS pos
				FROM resource_snapshots WHERE scope IN ?) ranked WHERE pos>?))`, scopes, now.AddDate(0, 0, -p.Days), scopes, cutoff, scopes, p.Versions)
			if deleted.Error != nil {
				return deleted.Error
			}
			snapshots += deleted.RowsAffected
			removed := tx.Where("scope IN ? AND removed_at<=?", scopes, cutoff).Delete(&resourceHead{})
			heads += removed.RowsAffected
			return removed.Error
		})
		if err != nil {
			return err
		}
		if len(scopes) < batch {
			break
		}
		last = scopes[len(scopes)-1]
	}
	slog.Info("resource history cleanup completed", "snapshots_deleted", snapshots, "heads_deleted", heads)
	return nil
}
