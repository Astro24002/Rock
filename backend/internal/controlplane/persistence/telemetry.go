package persistence

import (
	"context"
	"time"

	"github.com/google/uuid"
	"rock/internal/controlplane/delivery"
	"rock/internal/controlplane/telemetry"
)

type telemetryLogAccess struct {
	ID                                       uuid.UUID `gorm:"primaryKey"`
	TeamID, BindingID, ActorID, MembershipID uuid.UUID
	WindowStart, WindowEnd                   time.Time
	Outcome                                  string
}

func (telemetryLogAccess) TableName() string { return "telemetry_log_access" }

type TelemetryRequest struct {
	TeamID, BindingID, ActorID, MembershipID uuid.UUID
	Minutes                                  int
	Logs                                     bool
}

type TelemetryDeployment struct {
	ID            uuid.UUID  `json:"id"`
	Revision      int        `json:"revision"`
	Generation    int64      `json:"generation"`
	ConfigVersion int        `json:"config_version"`
	Status        string     `json:"status"`
	CreatedAt     time.Time  `json:"created_at"`
	FinishedAt    *time.Time `json:"finished_at,omitempty"`
	UpdatedAt     time.Time  `json:"-"`
}

type TelemetryWindow struct {
	telemetry.Result
	Topology    Topology              `json:"topology"`
	Deployments []TelemetryDeployment `json:"deployments"`
	Truncated   bool                  `json:"deployments_truncated"`
}

type TelemetrySource interface {
	Query(context.Context, telemetry.Scope, time.Time, time.Time, bool) telemetry.Result
}

type TelemetryStore struct {
	*Repository
	Source TelemetrySource
}

func (s *TelemetryStore) QueryTelemetry(ctx context.Context, in TelemetryRequest) (TelemetryWindow, error) {
	var empty TelemetryWindow
	if in.Minutes != 15 && in.Minutes != 60 && in.Minutes != 360 {
		return empty, delivery.ErrInvalid
	}
	db := s.db.WithContext(ctx)
	var binding delivery.Binding
	if err := db.Where("team_id=? AND id=?", in.TeamID, in.BindingID).Take(&binding).Error; err != nil {
		return empty, err
	}
	authorized := func() bool {
		m, err := s.FindEffectiveMembership(ctx, in.ActorID, in.TeamID, time.Now().UTC())
		return err == nil && m.Membership.ID == in.MembershipID && (!in.Logs || m.Membership.Role.CanDeliver())
	}
	if !authorized() {
		return empty, delivery.ErrProtected
	}
	end := time.Now().UTC().Truncate(time.Microsecond)
	start := end.Add(-time.Duration(in.Minutes) * time.Minute)
	rows := []TelemetryDeployment{}
	// Include rollouts that started before the window but were still in progress.
	err := db.Table("deployments d").Select("d.id,d.generation,d.status,d.config_version,d.created_at,d.updated_at,v.revision").
		Joins("JOIN releases v ON v.team_id=d.team_id AND v.id=d.release_id").
		Where("d.team_id=? AND d.binding_id=? AND d.created_at<=?", in.TeamID, in.BindingID, end).
		Where("(d.updated_at>=? OR d.status NOT IN ('succeeded','failed'))", start).
		Order("d.generation DESC").Limit(101).Scan(&rows).Error
	if err != nil {
		return empty, err
	}
	truncated := len(rows) > 100
	if truncated {
		rows = rows[:100]
	}
	for i := range rows {
		if rows[i].Status == "succeeded" || rows[i].Status == "failed" {
			rows[i].FinishedAt = &rows[i].UpdatedAt
		}
	}
	topology := s.bindingTopology(ctx, binding, end)
	scope := telemetry.Scope{TeamID: in.TeamID, ApplicationID: binding.ApplicationID, EnvironmentID: binding.EnvironmentID}
	if topology.Status == telemetry.StatusOK {
		scope.ComponentIDs = make(map[uuid.UUID]bool, len(topology.Components))
		for _, component := range topology.Components {
			scope.ComponentIDs[component.ID] = true
		}
	}
	audit := telemetryLogAccess{ID: uuid.New(), TeamID: in.TeamID, BindingID: binding.ID, ActorID: in.ActorID, MembershipID: in.MembershipID, WindowStart: start, WindowEnd: end, Outcome: "requested"}
	if in.Logs {
		if err := db.Create(&audit).Error; err != nil {
			return empty, err
		}
	}
	result := s.Source.Query(ctx, scope, start, end, in.Logs)
	allowed := authorized()
	if in.Logs {
		outcome := result.Logs.Status
		if !allowed {
			outcome = "denied"
		}
		// Finish the audit even if the browser disconnected during a remote read.
		finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		write := s.db.WithContext(finish).Model(&audit).Update("outcome", outcome)
		if write.Error != nil {
			return empty, write.Error
		}
		if write.RowsAffected != 1 {
			return empty, delivery.ErrProtected
		}
	}
	if !allowed {
		return empty, delivery.ErrProtected
	}
	return TelemetryWindow{Result: result, Topology: topology, Deployments: rows, Truncated: truncated}, nil
}
