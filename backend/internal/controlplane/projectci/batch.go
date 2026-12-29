package projectci

import (
	"time"

	"github.com/google/uuid"
)

const MaxBatchPlans = 4

type BatchPlan struct {
	ID      uuid.UUID `json:"id"`
	Version int       `json:"version"`
}

type BatchItem struct {
	BatchPlan
	RunID           uuid.UUID       `json:"run_id"`
	Build           DockerfileBuild `json:"build"`
	RegistryVersion int             `json:"registry_version"`
	Issue           string          `json:"issue,omitempty"`
}

type BuildBatch struct {
	ID         uuid.UUID   `json:"batch_id"`
	ActorID    uuid.UUID   `json:"actor_id"`
	TeamID     uuid.UUID   `json:"team_id"`
	ProjectID  uuid.UUID   `json:"project_id"`
	SnapshotID uuid.UUID   `json:"snapshot_id"`
	Branch     string      `json:"branch"`
	Commit     string      `json:"commit"`
	Namespace  string      `json:"namespace"`
	ExpiresAt  time.Time   `json:"expires_at"`
	Items      []BatchItem `json:"items"`
}
