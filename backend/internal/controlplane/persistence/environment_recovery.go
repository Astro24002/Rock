package persistence

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"rock/internal/controlplane/namespaceops"
	"rock/internal/controlplane/task"
)

func (r *Repository) RunEnvironmentLifecycle(ctx context.Context, report task.Report) {
	s := NewEnvironmentLifecycle(r)
	task.Poll(ctx, 30*time.Second, 1, func(ctx context.Context) error {
		return errors.Join(s.recoverCreates(ctx), s.refreshReclaims(ctx, uuid.Nil, 25))
	}, report)
}

func (s *EnvironmentLifecycle) recoverCreates(ctx context.Context) error {
	var cmds []environmentCommand
	if err := s.db.WithContext(ctx).Where("action='environment.create' AND status IN ('queued','creating','received') AND updated_at<?", time.Now().UTC().Add(-time.Minute)).Order("updated_at").Limit(25).Find(&cmds).Error; err != nil {
		return err
	}
	var failure error
	for _, cmd := range cmds {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if cmd.Status != "received" {
			// There is no proof of ownership. Keep the name fenced for review.
			if err := s.failCreate(ctx, &cmd, "exception"); err != nil {
				failure = err
			}
			continue
		}
		var l namespaceLifecycle
		if err := s.db.WithContext(ctx).Where("operation_id=? AND status='creating'", cmd.ID).Take(&l).Error; err != nil {
			failure = err
			continue
		}
		api, err := s.connect()
		if err != nil {
			return err
		}
		if err := s.activate(ctx, api, &cmd, l); err != nil {
			failure = err
		}
		api.Close()
	}
	return failure
}

func (s *EnvironmentLifecycle) refreshReclaims(ctx context.Context, tid uuid.UUID, limit int) error {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	q := retiredLifecycle(s.db.WithContext(ctx)).Where("l.status='reclaiming' AND l.reclaim_id IS NOT NULL").Order("l.updated_at,l.id").Limit(limit)
	if tid != uuid.Nil {
		q = q.Where("l.team_id=?", tid)
	}
	var rows []namespaceLifecycle
	if err := q.Find(&rows).Error; err != nil || len(rows) == 0 {
		return err
	}
	api, err := s.connect()
	if err != nil {
		return err
	}
	defer api.Close()
	var failure error
	for _, l := range rows {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err = api.Verify(ctx, l.Name, *l.UID, false)
		status := "exception"
		fields := map[string]any{}
		switch {
		case errors.Is(err, namespaceops.ErrAbsent):
			status = "completed"
			fields["active_marker"] = nil
		case errors.Is(err, namespaceops.ErrChanged):
			// Never delete a replacement or release its name automatically.
		default:
			// Still present, terminating, forbidden, or unknown: rotate the
			// observation queue without treating any of these as success.
			if err != nil {
				failure = err
			}
			if err := s.db.WithContext(ctx).Model(&l).Where("status='reclaiming'").Update("updated_at", time.Now().UTC()).Error; err != nil {
				failure = err
			}
			continue
		}
		err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			var cmd environmentCommand
			if err := tx.Clauses(envLock).Where("id=? AND object_id=? AND action='reclaim.confirm' AND status='reclaiming'", l.ReclaimID, l.ID).Take(&cmd).Error; err != nil {
				return err
			}
			if err := l.advance(tx, status, fields); err != nil {
				return err
			}
			return cmd.transition(tx, status)
		})
		if err != nil {
			failure = err
		}
	}
	return failure
}
