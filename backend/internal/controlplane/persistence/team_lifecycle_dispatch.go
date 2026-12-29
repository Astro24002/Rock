package persistence

import (
	"context"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"rock/internal/controlplane/outbox"
)

// A hold survives restarts, lease expiry and re-enabling the team. A CI run
// and its subsequent artifact check share the same operation ID.
type teamDispatchHold struct {
	OperationID string `gorm:"primaryKey"`
	TeamID      string `gorm:"index"`
}

func holdTeamDispatch(tx *gorm.DB, id string) error {
	for _, q := range []*gorm.DB{
		tx.Table("deployments").Where("team_id=? AND status IN ('queued','applying','observing')", id),
		tx.Table("project_ci_runs").Where("team_id=? AND (status IN ('pending','running') OR EXISTS (SELECT 1 FROM outbox_messages m WHERE m.operation_id=project_ci_runs.id AND m.event_type='artifact.discovered' AND m.status IN ('pending','processing')))", id),
		tx.Table("verifications").Where("team_id=? AND status IN ('pending','running')", id),
	} {
		var ids []string
		if err := q.Clauses(clause.Locking{Strength: "UPDATE"}).Pluck("id", &ids).Error; err != nil {
			return err
		}
		if len(ids) == 0 {
			continue
		}
		holds := make([]teamDispatchHold, len(ids))
		for i, op := range ids {
			holds[i] = teamDispatchHold{OperationID: op, TeamID: id}
		}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).CreateInBatches(holds, 250).Error; err != nil {
			return err
		}
	}
	return nil
}

const dispatchEnabled = `t.status='active' AND t.deleted_at IS NULL AND t.platform_marker IS NULL AND h.operation_id IS NULL`

// Filter before LIMIT so a held operation cannot starve other teams. A
// pinned workflow can still be polled, but cannot be submitted or stopped.
func dispatchableEvents(q *gorm.DB, kind outbox.EventType) *gorm.DB {
	table, condition := "project_ci_runs", dispatchEnabled
	switch kind {
	case outbox.EventDeploymentRequested:
		table = "deployments"
	case outbox.EventProjectCIRequested:
		condition = "(" + dispatchEnabled + ") OR JSON_EXTRACT(w.result,'$.workflow_uid') IS NOT NULL"
		if q.Dialector.Name() == "postgres" {
			condition = "(" + dispatchEnabled + ") OR convert_from(w.result, 'UTF8')::json->'workflow_uid' IS NOT NULL"
		}
	}
	return q.Where(`EXISTS (SELECT 1 FROM ` + table + ` w JOIN teams t ON t.id=w.team_id
		LEFT JOIN team_dispatch_holds h ON h.operation_id=w.id
		WHERE w.id=outbox_messages.aggregate_id AND (` + condition + `))`)
}

func (r *Repository) TeamDispatchAllowed(ctx context.Context, teamID, op string) bool {
	var count int64
	err := r.db.WithContext(ctx).Table("teams t").Joins("LEFT JOIN team_dispatch_holds h ON h.operation_id=?", op).
		Where("t.id=? AND "+dispatchEnabled, teamID).Count(&count).Error
	return err == nil && count == 1
}
