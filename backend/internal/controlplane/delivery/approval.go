package delivery

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

type ApprovalPolicy struct {
	TeamID              uuid.UUID `json:"-" gorm:"primaryKey"`
	EnvironmentID       uuid.UUID `json:"environment_id" gorm:"primaryKey"`
	Version             int       `json:"version" gorm:"primaryKey;autoIncrement:false"`
	OperationID         uuid.UUID `json:"operation_id"`
	Publisher           uuid.UUID `json:"publisher"`
	Reviewer            uuid.UUID `json:"reviewer"`
	PublisherMembership uuid.UUID `json:"publisher_membership"`
	ReviewerMembership  uuid.UUID `json:"reviewer_membership"`
	PublisherVersion    int       `json:"publisher_version"`
	ReviewerVersion     int       `json:"reviewer_version"`
}

type ApprovalAction struct {
	TeamID    uuid.UUID        `json:"team_id"`
	Action    string           `json:"action"`
	SubjectID uuid.UUID        `json:"subject_id"`
	Version   int              `json:"version,omitempty"`
	Publisher uuid.UUID        `json:"publisher,omitempty"`
	Reviewer  uuid.UUID        `json:"reviewer,omitempty"`
	Target    PromotionRequest `json:"target,omitempty"`
	Hash      string           `json:"hash,omitempty"`
	Reason    string           `json:"reason,omitempty"`
	Recovery  string           `json:"recovery,omitempty"`
}

type PromotionApproval struct {
	ID              uuid.UUID       `json:"id" gorm:"primaryKey"`
	TeamID          uuid.UUID       `json:"team_id"`
	DeploymentID    uuid.UUID       `json:"deployment_id"`
	EnvironmentID   uuid.UUID       `json:"environment_id"`
	PolicyVersion   int             `json:"policy_version"`
	PlanHash        string          `json:"plan_hash"`
	Snapshot        json.RawMessage `json:"snapshot" gorm:"type:json"`
	RequestedBy     uuid.UUID       `json:"requested_by"`
	Reason          string          `json:"reason"`
	Recovery        string          `json:"recovery"`
	CreatedAt       time.Time       `json:"created_at"`
	ExpiresAt       time.Time       `json:"expires_at"`
	Status          string          `json:"status"`
	DecidedBy       *uuid.UUID      `json:"decided_by,omitempty"`
	DecisionID      *uuid.UUID      `json:"decision_id,omitempty"`
	DecidedAt       *time.Time      `json:"decided_at,omitempty"`
	ConsumedBy      *uuid.UUID      `json:"consumed_by,omitempty" gorm:"uniqueIndex:uk_approval_consumption"`
	Comment         string          `json:"comment,omitempty"`
	EffectiveStatus string          `json:"effective_status" gorm:"-"`
	ReviewHash      string          `json:"review_hash" gorm:"-"`
}

// Bind a decision to the exact request, including its recovery procedure and deadline.
func (a PromotionApproval) Digest() string {
	return Hash([]any{"promotion-review-v1", a.ID, a.TeamID, a.PlanHash, a.RequestedBy, a.Reason, a.Recovery, a.ExpiresAt.UTC()})
}
