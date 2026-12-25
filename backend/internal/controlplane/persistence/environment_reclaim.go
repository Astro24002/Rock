package persistence

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/namespaceops"
)

type environmentPlan struct {
	ID                                     uuid.UUID `gorm:"primaryKey"`
	LifecycleID, OperationID, ActorID, UID uuid.UUID
	Version                                int
	Name, Digest, Counts                   string
	ExpiresAt                              time.Time
	ConsumedAt                             *time.Time
}

type EnvironmentPreflight struct {
	PlanID    uuid.UUID      `json:"plan_id"`
	ExpiresAt time.Time      `json:"expires_at"`
	Name      string         `json:"name"`
	Counts    map[string]int `json:"counts"`
	PVCRisk   bool           `json:"pvc_risk"`
}

type EnvironmentReclaim struct {
	ID            uuid.UUID      `json:"id"`
	OperationID   uuid.UUID      `json:"operation_id"`
	TeamID        uuid.UUID      `json:"team_id"`
	TeamName      string         `json:"team_name"`
	EnvironmentID uuid.UUID      `json:"environment_id"`
	Name          string         `json:"name"`
	UID           uuid.UUID      `json:"uid"`
	Status        string         `json:"status"`
	Version       int            `json:"version"`
	DeletedBy     uuid.UUID      `json:"deleted_by"`
	DeletedAt     time.Time      `json:"deleted_at"`
	CheckedAt     *time.Time     `json:"checked_at,omitempty"`
	Counts        map[string]int `json:"counts,omitempty" gorm:"-"`
	PVCRisk       *bool          `json:"pvc_risk,omitempty" gorm:"-"`
	InventoryJSON string         `json:"-"`
}

func retiredLifecycle(tx *gorm.DB) *gorm.DB {
	return ownedLifecycle(tx).Where("e.status='deleted' AND e.deleted_at IS NOT NULL AND e.active_marker IS NULL AND l.deleted_at IS NOT NULL AND l.deleted_by IS NOT NULL")
}

func (s *EnvironmentLifecycle) Reclaims(ctx context.Context, actor, tid uuid.UUID, status string) ([]EnvironmentReclaim, error) {
	if _, err := s.FindEffectivePlatformAdmin(ctx, actor, time.Now().UTC()); err != nil {
		return nil, err
	}
	if !slices.Contains([]string{"", "pending", "reclaiming", "completed", "exception"}, status) {
		return nil, ErrEnvironmentInput
	}
	if status == "" || status == "reclaiming" || status == "completed" {
		s.refreshReclaims(ctx, tid, 5)
	}
	q := retiredLifecycle(s.db.WithContext(ctx)).Joins("JOIN teams t ON t.id=l.team_id").
		Joins("LEFT JOIN environment_plans p ON p.id=(SELECT id FROM environment_plans WHERE lifecycle_id=l.id ORDER BY expires_at DESC,id DESC LIMIT 1)").
		Select("l.id,COALESCE(l.reclaim_id,l.operation_id) AS operation_id,l.team_id,t.name AS team_name,l.environment_id,l.name,l.uid,l.status,l.version,l.deleted_by,l.deleted_at,p.counts AS inventory_json,p.expires_at AS checked_at")
	if tid != uuid.Nil {
		q = q.Where("l.team_id=?", tid)
	}
	if status != "" {
		q = q.Where("l.status=?", status)
	}
	rows := []EnvironmentReclaim{}
	if err := q.Order("l.deleted_at DESC,l.id").Find(&rows).Error; err != nil {
		return nil, err
	}
	for i := range rows {
		row := &rows[i]
		if row.CheckedAt == nil {
			continue
		}
		checked := row.CheckedAt.Add(-reclaimPlanTTL)
		row.CheckedAt = &checked
		if err := json.Unmarshal([]byte(row.InventoryJSON), &row.Counts); err != nil {
			return nil, err
		}
		risk := row.Counts["persistentvolumeclaims"] > 0
		row.PVCRisk = &risk
	}
	return rows, nil
}

const reclaimPlanTTL = 5 * time.Minute

func pendingLifecycle(tx *gorm.DB, id uuid.UUID) (namespaceLifecycle, error) {
	var l namespaceLifecycle
	err := retiredLifecycle(tx).Clauses(envLock).Where("l.id=?", id).Take(&l).Error
	if err != nil {
		return l, err
	}
	if l.Status != "pending" || l.ActiveMarker == nil || l.UID == nil || l.ReclaimID != nil {
		return l, ErrEnvironmentConflict
	}
	if err := rejectEnvironmentReferences(tx.Model(&namespaceGrant{}).Where("namespace=? OR uid=? OR environment_id=?", l.Name, l.UID, l.EnvironmentID)); err != nil {
		return l, err
	}
	if err := rejectEnvironmentReferences(tx.Model(&credential.DeploymentTarget{}).Where("namespace=?", l.Name)); err != nil {
		return l, err
	}
	if err := rejectEnvironmentReferences(tx.Model(&credential.DeliveryEnvironment{}).Where("name=? AND deleted_at IS NULL", l.Name)); err != nil {
		return l, err
	}
	return l, l.unused(tx)
}

func validPlan(tx *gorm.DB, id, actor uuid.UUID, l namespaceLifecycle, confirm string) (environmentPlan, error) {
	var p environmentPlan
	err := tx.Clauses(envLock).Where("id=? AND actor_id=? AND lifecycle_id=? AND consumed_at IS NULL", id, actor, l.ID).Take(&p).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return p, ErrEnvironmentConflict
	}
	if err != nil {
		return p, err
	}
	if p.Name != confirm || p.Name != l.Name || p.UID != *l.UID || p.Version != l.Version || p.OperationID != l.OperationID || !p.ExpiresAt.After(time.Now().UTC()) {
		return p, ErrEnvironmentConflict
	}
	return p, nil
}

func (s *EnvironmentLifecycle) Preflight(ctx context.Context, a EnvironmentActor, id uuid.UUID) (EnvironmentPreflight, error) {
	cmd := newEnvironmentCommand(a, "reclaim.preflight", uuid.Nil, id, nil)
	result, err := s.reclaim(ctx, cmd, uuid.Nil, "")
	if err != nil {
		return EnvironmentPreflight{}, err
	}
	var p environmentPlan
	if err := s.db.WithContext(ctx).Where("id=? AND actor_id=? AND lifecycle_id=?", result.ID, a.ID, id).Take(&p).Error; err != nil {
		return EnvironmentPreflight{}, err
	}
	out := EnvironmentPreflight{PlanID: p.ID, ExpiresAt: p.ExpiresAt, Name: p.Name}
	if err := json.Unmarshal([]byte(p.Counts), &out.Counts); err != nil {
		return EnvironmentPreflight{}, err
	}
	out.PVCRisk = out.Counts["persistentvolumeclaims"] > 0
	return out, nil
}

func (s *EnvironmentLifecycle) Confirm(ctx context.Context, a EnvironmentActor, id, plan uuid.UUID, confirm string) (EnvironmentResult, error) {
	if plan == uuid.Nil || confirm == "" {
		return EnvironmentResult{}, ErrEnvironmentInput
	}
	cmd := newEnvironmentCommand(a, "reclaim.confirm", uuid.Nil, id, []any{plan, confirm})
	return s.reclaim(ctx, cmd, plan, confirm)
}

// Do not hold SQL locks over discovery or pagination. Validate both before
// touching the cluster and again against current rows when claiming the plan.
func (s *EnvironmentLifecycle) reclaim(ctx context.Context, cmd environmentCommand, planID uuid.UUID, confirm string) (EnvironmentResult, error) {
	var before namespaceLifecycle
	var prior environmentCommand
	var replay bool
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := cmd.authorize(tx); err != nil {
			return err
		}
		var err error
		prior, replay, err = cmd.replay(tx)
		if replay || err != nil {
			return err
		}
		before, err = pendingLifecycle(tx, cmd.ObjectID)
		if err == nil && planID != uuid.Nil {
			_, err = validPlan(tx, planID, cmd.ActorID, before, confirm)
		}
		return err
	})
	if err != nil {
		s.auditEnvironmentFailure(ctx, cmd, err)
		return EnvironmentResult{}, err
	}
	if replay {
		if prior.Status == "inventory_changed" {
			return prior.EnvironmentResult, ErrEnvironmentConflict
		}
		return prior.EnvironmentResult, nil
	}
	api, err := s.connect()
	if err != nil {
		s.auditEnvironmentFailure(ctx, cmd, err)
		return EnvironmentResult{}, err
	}
	defer api.Close()
	check, cancel := context.WithTimeout(ctx, 18*time.Second)
	defer cancel()
	inv, err := api.Inventory(check, before.Name, *before.UID)
	if err != nil || inv.Digest == "" || inv.Counts == nil {
		if err == nil {
			err = namespaceops.ErrUnavailable
		}
		if errors.Is(err, namespaceops.ErrChanged) {
			_ = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
				if err := before.advance(tx, "exception", map[string]any{}); err != nil {
					return err
				}
				return cmd.event(tx, "uid_changed")
			})
		}
		s.auditEnvironmentFailure(ctx, cmd, err)
		return EnvironmentResult{}, err
	}
	cmd, replay, err = s.environmentWrite(ctx, cmd, func(tx *gorm.DB, c *environmentCommand) error {
		l, err := pendingLifecycle(tx, c.ObjectID)
		if err != nil {
			return err
		}
		if l.Version != before.Version || l.OperationID != before.OperationID || l.Name != before.Name || *l.UID != *before.UID {
			return ErrEnvironmentConflict
		}
		c.TeamID = &l.TeamID
		now := time.Now().UTC()
		if planID == uuid.Nil {
			counts, _ := json.Marshal(inv.Counts)
			p := environmentPlan{ID: c.ID, LifecycleID: l.ID, OperationID: l.OperationID, ActorID: c.ActorID, UID: *l.UID, Version: l.Version, Name: l.Name, Digest: inv.Digest, Counts: string(counts), ExpiresAt: now.Add(reclaimPlanTTL)}
			return tx.Create(&p).Error
		}
		p, err := validPlan(tx, planID, c.ActorID, l, confirm)
		if err != nil {
			return err
		}
		res := tx.Model(&p).Where("consumed_at IS NULL AND expires_at>?", now).Update("consumed_at", now)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected != 1 {
			return ErrEnvironmentConflict
		}
		if inv.Digest != p.Digest {
			// Consume the stale plan even if the inventory later reverts.
			c.Status = "inventory_changed"
			return nil
		}
		c.Status = "reclaiming"
		return l.advance(tx, c.Status, map[string]any{"reclaim_id": c.ID})
	})
	if err == nil && cmd.Status == "inventory_changed" {
		return cmd.EnvironmentResult, ErrEnvironmentConflict
	}
	if err != nil || replay || planID == uuid.Nil {
		return cmd.EnvironmentResult, err
	}
	// The intent is now committed. Even on timeout or crash recovery is
	// observation-only; it can never issue a second DELETE.
	finish, stop := context.WithTimeout(context.WithoutCancel(ctx), 9*time.Second)
	defer stop()
	err = api.Delete(finish, before.Name, *before.UID)
	if err != nil {
		s.auditEnvironmentFailure(ctx, cmd, err)
		return cmd.EnvironmentResult, err
	}
	err = cmd.event(s.db.WithContext(finish), "accepted")
	return cmd.EnvironmentResult, err
}
