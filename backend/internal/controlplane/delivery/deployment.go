package delivery

import (
	"encoding/json"
	"slices"
	"time"

	"github.com/google/uuid"
)

type Request struct {
	PlanRequest
	RollbackSafety string    `json:"rollback_safety,omitempty"`
	ExitPlan       string    `json:"exit_plan,omitempty"`
	PlanHash       string    `json:"plan_hash"`
	ExpiresAt      time.Time `json:"expires_at"`
	Reason         string    `json:"reason"`
}

type Deployment struct {
	RestoreFrom    *uuid.UUID      `json:"restore_from,omitempty"`
	RollbackSafety string          `json:"rollback_safety"`
	ExitPlan       string          `json:"exit_plan,omitempty"`
	ID             uuid.UUID       `json:"id" gorm:"primaryKey"`
	TeamID         uuid.UUID       `json:"team_id" gorm:"uniqueIndex:uk_generation"`
	BindingID      uuid.UUID       `json:"binding_id" gorm:"uniqueIndex:uk_generation"`
	Generation     int64           `json:"generation" gorm:"uniqueIndex:uk_generation"`
	ConfigVersion  int             `json:"config_version"`
	ReleaseID      uuid.UUID       `json:"release_id"`
	ActorID        uuid.UUID       `json:"actor_id"`
	MembershipID   uuid.UUID       `json:"-"`
	PlanHash       string          `json:"plan_hash"`
	Snapshot       json.RawMessage `json:"snapshot,omitempty" gorm:"type:json"`
	Reason         string          `json:"reason"`
	Status         string          `json:"status"`
	CreatedAt      time.Time       `json:"created_at"`
	UpdatedAt      time.Time       `json:"updated_at"`
}

type DeploymentSummary struct {
	Deployment
	Maintenance *Maintenance `json:"maintenance,omitempty" gorm:"serializer:json"`
}

type Event struct {
	ID           int64     `json:"id" gorm:"primaryKey"`
	DeploymentID uuid.UUID `json:"deployment_id"`
	Status       string    `json:"status"`
	Component    string    `json:"component,omitempty"`
	Kind         string    `json:"kind,omitempty"`
	Code         string    `json:"code"`
	CreatedAt    time.Time `json:"created_at"`
}

func (Event) TableName() string { return "deployment_events" }

// FrozenPlan validates the original request, not its eligibility for another action.
func (d Deployment) FrozenPlan() (Plan, error) {
	var p Plan
	if json.Unmarshal(d.Snapshot, &p) != nil || Hash(p) != d.PlanHash || p.Binding.ID != d.BindingID || p.Binding.TeamID != d.TeamID || p.Binding.Generation+1 != d.Generation || p.ReleaseID != d.ReleaseID || p.Binding.Version != d.ConfigVersion || p.Renderer != "stateless-v1" {
		return Plan{}, ErrConflict
	}
	return p, nil
}

type FeedEntry struct {
	Deployment
	Application       string `json:"application"`
	Environment       string `json:"environment"`
	AccessLevel       string `json:"access_level"`
	Actor             string `json:"actor"`
	Revision          int    `json:"revision"`
	CurrentGeneration int64  `json:"current_generation"`
	CurrentVersion    int    `json:"current_version"`
}

// Attach only the live resource preconditions to a fresh, server-resolved plan.
func (p *Plan) Confirm(in Request, observed Plan, now time.Time) error {
	if (!p.AllowDirect() && !p.ApprovedStaging()) || observed.AccessLevel != p.AccessLevel || observed.Protection != p.Protection {
		return ErrProtected
	}
	if (p.Approval == nil) != (in.ApprovalID == nil) || p.Approval != nil && (*in.ApprovalID != p.Approval.ID || observed.Approval == nil || *observed.Approval != *p.Approval) {
		return ErrConflict
	}
	if (p.RestoreFrom == nil) != (in.RestoreFrom == nil) || p.RestoreFrom != nil && *p.RestoreFrom != *in.RestoreFrom {
		return ErrConflict
	}
	if (p.Maintenance == nil) != (in.Maintenance == nil) {
		return ErrConflict
	}
	if m := p.Maintenance; m != nil {
		if !in.ValidMaintenance() || m.Action != in.Maintenance.Action || p.maintenanceField() == "" ||
			observed.Maintenance == nil || *m != *observed.Maintenance ||
			m.Action == "scale" && p.Resources.Replicas != in.Maintenance.Replicas {
			return ErrConflict
		}
	}
	// Scaling and restoring a previous configuration append one config version.
	version := in.ConfigVersion
	if p.RestoreFrom != nil && p.Binding.Version != version || p.Maintenance != nil && p.Maintenance.Action == "scale" {
		version++
	}
	if !now.Before(in.ExpiresAt) || in.ExpiresAt.After(p.ExpiresAt) || len(observed.Components) != len(p.Components) || p.ReleaseID != in.ReleaseID || p.Binding.Generation != in.ExpectedGeneration || p.Binding.Version != version {
		return ErrConflict
	}
	p.ExpiresAt = in.ExpiresAt.UTC()
	for i, c := range observed.Components {
		if c.ID != p.Components[i].ID || len(c.Changes) != 2 {
			return ErrConflict
		}
		if p.Maintenance != nil {
			field := p.maintenanceField()
			if c.Changes[0].Action != "update" || !slices.Equal(c.Changes[0].Fields, []string{field}) || c.Changes[1].Action != "unchanged" || len(c.Changes[1].Fields) != 0 {
				return ErrConflict
			}
		}
		for j, d := range c.Changes {
			if d.Kind != [2]string{"Deployment", "Service"}[j] {
				return ErrConflict
			}
			switch d.Action {
			case "create":
				if d.UID != "" || d.ResourceVersion != "" {
					return ErrConflict
				}
			case "update", "unchanged":
				if d.UID == "" || d.ResourceVersion == "" {
					return ErrConflict
				}
			default:
				return ErrConflict
			}
		}
		p.Components[i].Changes = c.Changes
	}
	if Hash(*p) != in.PlanHash {
		return ErrConflict
	}
	return nil
}
