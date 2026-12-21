package delivery

import "github.com/google/uuid"

type PromotionRequest struct {
	TargetID      uuid.UUID `json:"target_id"`
	TargetVersion int       `json:"target_version"`
	Resources
}

// PromotionPreview is an offline comparison, deliberately not a deployable Plan.
// Both environments reference one immutable component list.
type PromotionPreview struct {
	Destination    *Binding           `json:"destination,omitempty"`
	ConfigHash     string             `json:"config_hash,omitempty"`
	EnvironmentID  uuid.UUID          `json:"environment_id"`
	TargetName     string             `json:"target_name"`
	SourceHash     string             `json:"source_hash"`
	VerificationID string             `json:"verification_id,omitempty"`
	Policy         *ApprovalPolicy    `json:"policy,omitempty"`
	PlanHash       string             `json:"plan_hash,omitempty"`
	DeploymentID   uuid.UUID          `json:"deployment_id"`
	ReleaseID      uuid.UUID          `json:"release_id"`
	Revision       int                `json:"revision"`
	Components     []PlannedComponent `json:"components"`
	Source         Resources          `json:"source"`
	Target         PromotionRequest   `json:"target"`
	Environment    string             `json:"environment"`
	Protection     string             `json:"protection"`
	AccessLevel    string             `json:"access_level"`
	Namespace      string             `json:"namespace"`
	Blockers       []string           `json:"blockers"`
}
