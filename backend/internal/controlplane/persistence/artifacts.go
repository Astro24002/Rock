package persistence

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm/clause"
	"rock/internal/controlplane/outbox"
	"rock/internal/controlplane/projectci"
)

type artifactRow struct {
	ID           string `gorm:"primaryKey"`
	TeamID       string `gorm:"uniqueIndex:uk_artifact_identity"`
	RegistryHost string `gorm:"uniqueIndex:uk_artifact_identity"`
	Repository   string `gorm:"uniqueIndex:uk_artifact_identity"`
	Digest       string `gorm:"uniqueIndex:uk_artifact_identity"`
	CreatedAt    time.Time
}

func (artifactRow) TableName() string { return "artifacts" }

type artifactOriginRow struct {
	ID                string `gorm:"primaryKey"`
	TeamID            string `gorm:"uniqueIndex:uk_origin_run"`
	ArtifactID        string
	ProjectID         string
	RunID             string `gorm:"uniqueIndex:uk_origin_run"`
	OutputName        string `gorm:"uniqueIndex:uk_origin_run"`
	CommitSHA         string `gorm:"column:commit_sha"`
	Branch            string
	WorkflowTemplate  string
	DefinitionVersion int
	RegistryKey       string
	RegistryVersion   int
	RegistryNamespace string
	ImageReference    string
	Availability      string
	Reason            string
	CheckedAt         *time.Time
	CreatedAt         time.Time
}

func (artifactOriginRow) TableName() string { return "artifact_origins" }

// The caller owns the CI lease and transaction. Concurrent builds can publish
// identical content, but each must retain its own immutable provenance.
func (r *Repository) registerArtifact(ctx context.Context, run projectci.Run, result projectci.Result, path string, now time.Time) error {
	cfg := run.Configuration
	item := artifactRow{ID: uuid.NewString(), TeamID: run.TeamID.String(), RegistryHost: cfg.Environment["registry"], Repository: path, Digest: result.ArtifactDigest, CreatedAt: now}
	insert := clause.OnConflict{DoNothing: true}
	if err := r.db.Clauses(insert).Create(&item).Error; err != nil {
		return err
	}
	// A locking read sees a concurrent winner even under REPEATABLE READ.
	var stored artifactRow
	if err := r.db.Clauses(clause.Locking{Strength: "UPDATE"}).Where("team_id = ? AND registry_host = ? AND repository = ? AND digest = ?", item.TeamID, item.RegistryHost, path, item.Digest).Take(&stored).Error; err != nil {
		return err
	}
	origin := artifactOriginRow{
		ID: uuid.NewString(), TeamID: item.TeamID, ArtifactID: stored.ID, ProjectID: run.ProjectID.String(),
		RunID: run.ID.String(), OutputName: "image", CommitSHA: run.Commit, Branch: run.Branch,
		WorkflowTemplate: cfg.Template, DefinitionVersion: cfg.DefinitionVersion,
		RegistryKey: cfg.RegistryKey, RegistryVersion: cfg.RegistryVersion, RegistryNamespace: cfg.Environment["registry-namespace"],
		ImageReference: result.ArtifactReference, Availability: "pending", CreatedAt: now,
	}
	if err := r.db.Clauses(insert).Create(&origin).Error; err != nil {
		return err
	}
	var saved artifactOriginRow
	if err := r.db.Where("team_id = ? AND run_id = ? AND output_name = ?", item.TeamID, origin.RunID, origin.OutputName).Take(&saved).Error; err != nil {
		return err
	}
	if saved.ID != origin.ID {
		if saved.ArtifactID != stored.ID || saved.ImageReference != origin.ImageReference || saved.CommitSHA != origin.CommitSHA || saved.ProjectID != origin.ProjectID {
			return projectci.ErrConflict
		}
		return nil
	}
	payload, err := json.Marshal(map[string]string{"team_id": item.TeamID, "origin_id": origin.ID, "artifact_id": stored.ID})
	if err != nil {
		return err
	}
	return r.CreateOutbox(ctx, outbox.Message{ID: uuid.New(), OperationID: run.ID, EventType: outbox.EventArtifactDiscovered,
		AggregateType: outbox.AggregateTypeProjectCI, AggregateID: run.ID, Payload: payload, CreatedAt: now, UpdatedAt: now, AvailableAt: now})
}
