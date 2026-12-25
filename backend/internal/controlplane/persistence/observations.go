package persistence

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"math/rand/v2"
	"reflect"
	"sync"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"rock/internal/controlplane/delivery"
	"rock/internal/controlplane/task"
	"rock/internal/controlplane/team"
)

type runtimeRow struct {
	TeamID      uuid.UUID `gorm:"primaryKey"`
	BindingID   uuid.UUID `gorm:"primaryKey"`
	Generation  int64     `gorm:"primaryKey;autoIncrement:false"`
	SampledAt   time.Time
	NextAttempt time.Time
	Failures    int
	Sample      []byte `gorm:"type:json"`
}

func (runtimeRow) TableName() string { return "runtime_observations" }

// The overview never contacts a cluster. A new generation cannot inherit a prior healthy sample.
func (r *Repository) RuntimeOverview(ctx context.Context, team, id uuid.UUID, now time.Time) ([]delivery.Overview, error) {
	q := r.db.WithContext(ctx).Table("team_delivery_environments e").
		Select(`e.id AS environment_id,e.name AS environment,e.protection,
 CASE WHEN e.protection='production' THEN 'approval' ELSE e.access_level END AS access_level,b.id AS binding_id,b.application_id,
 a.name AS application,t.name AS target,b.namespace,b.mode,b.generation,d.status,d.config_version,d.id AS deployment_id,d.release_id,v.revision,o.sample`).
		Joins("LEFT JOIN application_bindings b ON b.team_id=e.team_id AND b.environment_id=e.id").
		Joins("LEFT JOIN applications a ON a.team_id=b.team_id AND a.id=b.application_id").
		Joins("LEFT JOIN team_deployment_targets t ON t.team_id=b.team_id AND t.id=b.target_id").
		Joins("LEFT JOIN deployments d ON d.team_id=b.team_id AND d.binding_id=b.id AND d.generation=b.generation").
		Joins("LEFT JOIN releases v ON v.team_id=d.team_id AND v.id=d.release_id").
		Joins("LEFT JOIN runtime_observations o ON o.team_id=d.team_id AND o.binding_id=d.binding_id AND o.generation=d.generation").
		Where("e.team_id=?", team)
	if id != uuid.Nil {
		q = q.Where("b.id=?", id)
	}
	items := []delivery.Overview{}
	if err := q.Order("e.name,a.name,b.id").Scan(&items).Error; err != nil {
		return nil, err
	}
	if id != uuid.Nil && len(items) != 1 {
		return nil, gorm.ErrRecordNotFound
	}
	for i := range items {
		it := &items[i]
		if it.DeploymentID == nil {
			it.Runtime.Health = "not_deployed"
			continue
		}
		if len(it.Sample) > 0 {
			if err := json.Unmarshal(it.Sample, &it.Runtime); err != nil {
				return nil, err
			}
		}
		it.Runtime = it.Runtime.At(now)
		if id == uuid.Nil {
			it.Runtime.Components = nil
		}
	}
	return items, nil
}

func (r *Repository) RuntimeEvents(ctx context.Context, team, id uuid.UUID) ([]delivery.RuntimeEvent, error) {
	items := []delivery.RuntimeEvent{}
	err := r.db.WithContext(ctx).Select("id,binding_id,generation,health,reason,sampled_at,snapshot IS NOT NULL AS has_snapshot").
		Where("team_id=? AND binding_id=?", team, id).Order("id DESC").Limit(50).Find(&items).Error
	return items, err
}

func (r *Repository) RuntimeEventDetail(ctx context.Context, team, binding uuid.UUID, id int64) (delivery.RuntimeEvent, error) {
	var event delivery.RuntimeEvent
	err := r.db.WithContext(ctx).Where("team_id=? AND binding_id=? AND id=?", team, binding, id).Take(&event).Error
	return event, err
}

func (r *Repository) saveObservation(ctx context.Context, d delivery.Deployment, at time.Time, state delivery.RuntimeState) error {
	at = at.UTC().Truncate(time.Microsecond)
	return r.db.WithContext(ctx).Transaction(func(db *gorm.DB) error {
		var binding delivery.Binding
		if err := db.Clauses(clause.Locking{Strength: "UPDATE"}).Where("team_id=? AND id=?", d.TeamID, d.BindingID).Take(&binding).Error; err != nil {
			return err
		}
		if binding.Generation != d.Generation {
			return nil
		}
		row := runtimeRow{TeamID: d.TeamID, BindingID: d.BindingID, Generation: d.Generation}
		err := db.Where("team_id=? AND binding_id=? AND generation=?", d.TeamID, d.BindingID, d.Generation).Take(&row).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if !at.After(row.SampledAt) {
			return nil
		}
		var prev delivery.RuntimeState
		if len(row.Sample) > 0 {
			if err = json.Unmarshal(row.Sample, &prev); err != nil {
				return err
			}
		}
		state.LastAttempt = &at
		if state.Error != "" {
			row.Failures = min(row.Failures+1, 4)
			state.LastSuccess = prev.LastSuccess
			state.Components = prev.Components
			state.Health = "unknown"
		} else {
			row.Failures = 0
			state.LastSuccess = &at
		}
		row.SampledAt = at
		row.NextAttempt = at.Add((30 * time.Second << row.Failures) + time.Duration(rand.IntN(5))*time.Second)
		row.Sample, err = json.Marshal(state)
		if err != nil {
			return err
		}
		if err = db.Save(&row).Error; err != nil {
			return err
		}
		record := func(sample delivery.RuntimeState, when time.Time) error {
			snapshot, err := json.Marshal(sample)
			if err != nil {
				return err
			}
			return db.Create(&delivery.RuntimeEvent{TeamID: d.TeamID, BindingID: d.BindingID, Generation: d.Generation, Health: sample.Health, Reason: sample.Error, SampledAt: when, Snapshot: snapshot}).Error
		}
		gap := prev.LastSuccess != nil && prev.Error == "" && !at.Before(prev.LastSuccess.Add(90*time.Second))
		if gap {
			expired := prev.LastSuccess.Add(90 * time.Second)
			if err = record(prev.At(expired), expired); err != nil {
				return err
			}
		}
		if gap || prev.Health != state.Health || prev.Error != state.Error || !reflect.DeepEqual(prev.Components, state.Components) {
			return record(state, at)
		}
		return nil
	})
}

// A consumed decision establishes provenance for read-only observation. Its
// short execution window must not stop monitoring an already running release.
func (r *Repository) observationAccess(ctx context.Context, d delivery.Deployment, p delivery.Plan, now time.Time) error {
	if !p.ApprovedStaging() {
		return r.deploymentAccess(ctx, p, d.ActorID, d.MembershipID, now)
	}
	var a delivery.PromotionApproval
	if err := r.db.WithContext(ctx).Where("team_id=? AND id=? AND consumed_by=? AND requested_by=? AND status='approved'", d.TeamID, p.Approval.ID, d.ID, d.ActorID).Take(&a).Error; err != nil {
		return err
	}
	if a.Digest() != p.Approval.ReviewHash || p.Approval.Publisher != d.ActorID || r.approvalMember(ctx, d.TeamID, d.ActorID, team.RoleRelease, now).ID != d.MembershipID {
		return delivery.ErrProtected
	}
	return nil
}

func (s *ProjectCIStore) observe(ctx context.Context, d delivery.Deployment) delivery.RuntimeState {
	p, err := d.FrozenPlan()
	if err != nil {
		return delivery.RuntimeState{Error: "INVALID_SNAPSHOT"}
	}
	if s.observationAccess(ctx, d, p, time.Now().UTC()) != nil {
		return delivery.RuntimeState{Error: "AUTHORITY_CHANGED"}
	}
	cfg, token, err := s.planTarget(ctx, p)
	defer clear(token)
	if err != nil {
		return delivery.RuntimeState{Error: "TARGET_CHANGED"}
	}
	state, err := p.Observe(ctx, cfg, token)
	if errors.Is(err, delivery.ErrConflict) {
		return delivery.RuntimeState{Error: "IDENTITY_CHANGED"}
	}
	if err != nil {
		return delivery.RuntimeState{Error: "UNREACHABLE"}
	}
	return state
}

func (s *ProjectCIStore) observeDue(ctx context.Context) error {
	var due []delivery.Deployment
	err := s.db.WithContext(ctx).Table("deployments d").Select("d.*").
		Joins("JOIN application_bindings b ON b.team_id=d.team_id AND b.id=d.binding_id AND b.generation=d.generation").
		Joins("LEFT JOIN runtime_observations o ON o.team_id=d.team_id AND o.binding_id=d.binding_id AND o.generation=d.generation").
		Where("o.next_attempt IS NULL OR o.next_attempt<=?", time.Now().UTC()).Order("o.next_attempt,d.created_at,d.id").Limit(12).Scan(&due).Error
	if err != nil {
		if ctx.Err() == nil {
			log.Print("runtime observation queue unavailable")
		}
		return err
	}
	jobs := make(chan delivery.Deployment, len(due))
	for _, d := range due {
		jobs <- d
	}
	close(jobs)
	var failure error
	var firstFailure sync.Once
	var group sync.WaitGroup
	for i := 0; i < min(len(due), 4); i++ {
		group.Go(func() {
			for d := range jobs {
				if ctx.Err() != nil {
					return
				}
				at := time.Now().UTC()
				state := s.observe(ctx, d)
				if ctx.Err() != nil {
					return
				}
				if err := s.saveObservation(ctx, d, at, state); err != nil {
					log.Print("runtime observation could not be saved")
					firstFailure.Do(func() { failure = err })
				} else if state.Error != "" {
					firstFailure.Do(func() { failure = errors.New("runtime observation failed") })
				}
			}
		})
	}
	group.Wait()
	return failure
}

func (s *ProjectCIStore) RunObserver(ctx context.Context, report task.Report) {
	task.Poll(ctx, 5*time.Second, 1, s.observeDue, report)
}
