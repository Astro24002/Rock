package persistence

import (
	"context"
	"log/slog"
	"time"

	"gorm.io/gorm"
)

const auditBatchSize = 200

// Never delete operations, organization or environment ledgers, resource
// submissions, or account command receipts. Their audit projections expire
// independently in PlatformAudit, even when cleanup is behind.
func (r *Repository) pruneAuditBatch(ctx context.Context, now time.Time, p RetentionPolicy) (int, int, error) {
	loginFloor, auditFloor := now.AddDate(0, 0, -p.LoginDays), now.AddDate(0, 0, -p.AuditDays)
	logins, events := 0, 0
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		for _, source := range []struct {
			table, stamp, condition string
			login                   bool
		}{
			{"account_events", "created_at", "action='login' AND key_hash IS NULL", true},
			{"platform_audit_events", "created_at", "action='login'", true},
			{"account_events", "created_at", "action IN ('logout','password.change') AND key_hash IS NULL", false},
			{"platform_audit_events", "created_at", "action<>'login'", false},
			{"runtime_log_access", "created_at", "", false},
			{"resource_log_access", "created_at", "", false},
			{"telemetry_log_access", "window_end", "", false},
		} {
			floor := auditFloor
			if source.login {
				floor = loginFloor
			}
			q := tx.Table(source.table).Where(source.stamp+" < ?", floor)
			if source.condition != "" {
				q = q.Where(source.condition)
			}
			var ids []string
			if err := q.Order(source.stamp+",id").Limit(auditBatchSize-logins-events).Pluck("id", &ids).Error; err != nil {
				return err
			}
			if len(ids) == 0 {
				continue
			}
			res := tx.Exec("DELETE FROM "+source.table+" WHERE id IN ?", ids)
			if res.Error != nil {
				return res.Error
			}
			if source.login {
				logins += int(res.RowsAffected)
			} else {
				events += int(res.RowsAffected)
			}
			if logins+events >= auditBatchSize {
				break
			}
		}
		return nil
	})
	if err != nil {
		return 0, 0, err
	}
	return logins, events, nil
}

func (r *Repository) prunePlatformAudit(ctx context.Context, now time.Time) error {
	p, err := r.RetentionSettings(ctx)
	deleted := map[string]int{"logins_deleted": 0, "events_deleted": 0}
	for batch := 0; err == nil && batch < 20; batch++ {
		var logins, events int
		logins, events, err = r.pruneAuditBatch(ctx, now, p)
		deleted["logins_deleted"] += logins
		deleted["events_deleted"] += events
		if logins+events < auditBatchSize {
			break
		}
	}
	result := "succeeded"
	if err != nil {
		result = "failed"
	}
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	writeErr := r.AppendPlatformAudit(finish, PlatformAuditWrite{Action: "retention.cleanup", Result: result, After: deleted})
	if err != nil {
		return err
	}
	return writeErr
}

func (r *Repository) RunPlatformAuditRetention(ctx context.Context) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for ctx.Err() == nil {
		run, cancel := context.WithTimeout(ctx, time.Minute)
		err := r.prunePlatformAudit(run, time.Now().UTC())
		cancel()
		if err != nil {
			slog.Error("platform audit retention failed")
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
