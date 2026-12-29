package persistence

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"sync"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"rock/internal/controlplane/workspaceruntime"
)

var workspaceExecutionLocks sync.Map

// Serialize external effects across expired lease takeovers as well as event types.
// MySQL named locks belong to a dedicated connection, never a pooled transaction.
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
	if r.db.Dialector.Name() == "mysql" {
		db, err := r.db.DB()
		if err != nil {
			return err
		}
		conn, err := db.Conn(ctx)
		if err != nil {
			return err
		}
		defer conn.Close()
		name := "rock-workspace-" + id.String()
		for {
			var acquired sql.NullInt64
			if err := conn.QueryRowContext(ctx, "SELECT GET_LOCK(?, 1)", name).Scan(&acquired); err != nil {
				return err
			}
			if acquired.Valid && acquired.Int64 == 1 {
				break
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
		}
		defer func() {
			release, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			if _, err := conn.ExecContext(release, "DO RELEASE_LOCK(?)", name); err != nil {
				// Discard the connection rather than returning an advisory lock to the pool.
				_ = conn.Raw(func(any) error { return driver.ErrBadConn })
			}
		}()
		return run()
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
