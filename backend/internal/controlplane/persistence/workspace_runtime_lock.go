package persistence

import (
	"context"
	"sync"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"rock/internal/controlplane/workspaceruntime"
)

var workspaceExecutionLocks sync.Map

// Serialize external effects across expired lease takeovers as well as event types.
func (r *Repository) WithWorkspaceRuntimeLock(ctx context.Context, claim workspaceruntime.Claim, run func() error) error {
	return r.WithWorkspaceExecutionLock(ctx, claim.WorkspaceID, func() error { return r.runCurrentWorkspaceLease(ctx, claim, run) })
}

func (r *Repository) WithWorkspaceExecutionLock(ctx context.Context, id uuid.UUID, run func() error) error {
	if r.db.Dialector.Name() == "postgres" {
		return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
			if err := tx.Exec("SELECT pg_advisory_xact_lock(hashtextextended(?, 0))", "rock-workspace-"+id.String()).Error; err != nil {
				return err
			}
			return run()
		})
	}
	entry, _ := workspaceExecutionLocks.LoadOrStore(id, make(chan struct{}, 1))
	lock := entry.(chan struct{})
	select {
	case lock <- struct{}{}:
		defer func() { <-lock }()
	case <-ctx.Done():
		return ctx.Err()
	}
	return run()
}
func (r *Repository) runCurrentWorkspaceLease(ctx context.Context, claim workspaceruntime.Claim, run func() error) error {
	var count int64
	if err := r.runtimeLease(ctx, claim, time.Now().UTC()).Count(&count).Error; err != nil {
		return err
	}
	if count != 1 {
		return workspaceruntime.ErrLeaseLost
	}
	return run()
}
