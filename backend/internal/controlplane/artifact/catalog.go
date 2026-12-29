package artifact

import (
	"time"

	"github.com/google/uuid"
	"rock/internal/controlplane/verification"
)

type Query struct {
	TeamID, ArtifactID, ProjectID, RunID, Cursor uuid.UUID
	RegistryKey, Digest                          string
	Limit                                        int
}

type Image struct {
	ID           string    `json:"id"`
	RegistryHost string    `json:"registry_host"`
	Repository   string    `json:"repository"`
	Digest       string    `json:"digest"`
	CreatedAt    time.Time `json:"created_at"`
}

type Origin struct {
	ID                string               `json:"id"`
	ProjectID         string               `json:"project_id"`
	ProjectName       string               `json:"project_name"`
	ArtifactID        string               `json:"artifact_id"`
	RunID             string               `json:"run_id"`
	PlanName          string               `json:"plan_name,omitempty" gorm:"-"`
	PlanVersion       int                  `json:"plan_version,omitempty" gorm:"-"`
	CommitSHA         string               `json:"commit_sha"`
	Branch            string               `json:"branch"`
	WorkflowTemplate  string               `json:"workflow_template"`
	DefinitionVersion int                  `json:"definition_version"`
	RegistryKey       string               `json:"registry_key"`
	RegistryVersion   int                  `json:"registry_version"`
	ImageReference    string               `json:"image_reference"`
	Digest            string               `json:"digest"`
	Availability      string               `json:"availability"`
	Verification      string               `json:"verification_status" gorm:"-"`
	PolicyVersion     int                  `json:"policy_version" gorm:"-"`
	Latest            *verification.Record `json:"latest_verification,omitempty" gorm:"-"`
	ReleaseBlocker    string               `json:"release_blocker" gorm:"-"`
	Reason            string               `json:"reason,omitempty"`
	CheckedAt         *time.Time           `json:"checked_at,omitempty"`
	CreatedAt         time.Time            `json:"created_at"`
}

type Page struct {
	Items []Image `json:"items"`
	Next  string  `json:"next_cursor,omitempty"`
}

type Detail struct {
	Image
	Origins []Origin `json:"origins"`
	Next    string   `json:"next_cursor,omitempty"`
}
