package delivery

import (
	"time"

	"github.com/google/uuid"
	"rock/internal/controlplane/credential"
)

type PlanRequest struct {
	ApprovalID         *uuid.UUID          `json:"approval_id,omitempty"`
	Maintenance        *MaintenanceRequest `json:"maintenance,omitempty"`
	RestoreFrom        *uuid.UUID          `json:"restore_from,omitempty"`
	ReleaseID          uuid.UUID           `json:"release_id"`
	ConfigVersion      int                 `json:"config_version"`
	ExpectedGeneration int64               `json:"expected_generation"`
}

type MaintenanceRequest struct {
	Action   string `json:"action"`
	Replicas int    `json:"replicas,omitempty"`
}

type Maintenance struct {
	Action         string `json:"action"`
	BeforeReplicas int    `json:"before_replicas"`
}

func (in PlanRequest) ValidMaintenance() bool {
	m := in.Maintenance
	if m == nil || in.RestoreFrom != nil || in.ExpectedGeneration < 1 || in.ConfigVersion < 1 || in.ReleaseID == uuid.Nil {
		return false
	}
	return m.Action == "restart" && m.Replicas == 0 || m.Action == "scale" && m.Replicas >= 1 && m.Replicas <= 100
}

type PlannedComponent struct {
	ID             uuid.UUID   `json:"id"`
	Name           string      `json:"name"`
	Image          string      `json:"image"`
	Port           int         `json:"port"`
	VerificationID uuid.UUID   `json:"verification_id"`
	PolicyHash     string      `json:"policy_hash"`
	DependsOn      []uuid.UUID `json:"depends_on"`
	Changes        []Change    `json:"changes"`
}

type Plan struct {
	Approval      *PromotionGrant    `json:"approval,omitempty"`
	Maintenance   *Maintenance       `json:"maintenance,omitempty"`
	RestoreFrom   *uuid.UUID         `json:"restore_from,omitempty"`
	Binding       Binding            `json:"binding"`
	ReleaseID     uuid.UUID          `json:"release_id"`
	Revision      int                `json:"revision"`
	ReleaseHash   string             `json:"release_hash"`
	ConfigHash    string             `json:"config_hash"`
	TargetVersion int                `json:"target_version"`
	Protection    string             `json:"protection"`
	AccessLevel   string             `json:"access_level,omitempty"`
	Renderer      string             `json:"renderer"`
	Resources     Resources          `json:"resources"`
	Components    []PlannedComponent `json:"components"`
	ExpiresAt     time.Time          `json:"expires_at"`
}

// Only the server attaches this reference after revalidating the signed promotion.
type PromotionGrant struct {
	ID         uuid.UUID `json:"id"`
	Publisher  uuid.UUID `json:"publisher"`
	ReviewHash string    `json:"review_hash"`
}

func (p Plan) ApprovedStaging() bool {
	return p.Protection == "staging" && p.AccessLevel == "approval" && p.Approval != nil &&
		p.Approval.ID != uuid.Nil && p.Approval.Publisher != uuid.Nil && p.Approval.ReviewHash != "" && p.Maintenance == nil && p.RestoreFrom == nil
}

func (p Plan) AllowDirect() bool {
	return p.Approval == nil && (credential.DeliveryEnvironment{Protection: p.Protection, AccessLevel: p.AccessLevel}).AllowDirect()
}
