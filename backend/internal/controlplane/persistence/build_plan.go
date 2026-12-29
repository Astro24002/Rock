package persistence

import (
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"rock/internal/controlplane/project"
	"rock/internal/controlplane/projectci"
)

// Each edit appends a revision. Only the current row claims the name.
type BuildPlan struct {
	projectci.PlanFields `gorm:"embedded"`
	PipelineDigest       string    `json:"pipeline_digest,omitempty"`
	ID                   uuid.UUID `json:"id" gorm:"primaryKey"`
	Version              int       `json:"version" gorm:"primaryKey;autoIncrement:false"`
	TeamID               uuid.UUID `json:"-"`
	ProjectID            uuid.UUID `json:"-" gorm:"uniqueIndex:uk_current_plan"`
	CurrentName          *string   `json:"-" gorm:"uniqueIndex:uk_current_plan"`
	OperationID          uuid.UUID `json:"-" gorm:"uniqueIndex"`
	Target               string    `json:"target"`
	UpdatedAt            time.Time `json:"updated_at"`
}

func (BuildPlan) TableName() string { return "project_build_plans" }

func (r *Repository) planQuery(ctx context.Context, p project.Project) *gorm.DB {
	return r.db.WithContext(ctx).Model(&BuildPlan{}).Where("team_id=? AND project_id=?", p.TeamID, p.ID)
}

func (r *Repository) BuildPlans(ctx context.Context, p project.Project, id uuid.UUID) ([]BuildPlan, error) {
	rows := []BuildPlan{}
	q := r.planQuery(ctx, p)
	if id == uuid.Nil {
		q = q.Where("current_name IS NOT NULL").Order("current_name")
	} else {
		q = q.Where("id=?", id).Order("version DESC")
	}
	if err := q.Find(&rows).Error; err != nil {
		return nil, err
	}
	if id != uuid.Nil && len(rows) == 0 {
		return nil, projectci.ErrNotFound
	}
	return rows, nil
}

func (r *Repository) PlanByOperation(ctx context.Context, p project.Project, op uuid.UUID) (BuildPlan, error) {
	var v BuildPlan
	err := r.planQuery(ctx, p).Where("operation_id=?", op).Take(&v).Error
	return v, err
}

func (r *Repository) currentPlan(ctx context.Context, p project.Project, id uuid.UUID, version int) (BuildPlan, error) {
	var v BuildPlan
	err := r.planQuery(ctx, p).Clauses(clause.Locking{Strength: "UPDATE"}).Where("id=? AND version=? AND current_name IS NOT NULL", id, version).Take(&v).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return v, projectci.ErrPlanChanged
	}
	return v, err
}

// Called inside RunCommand; replacing the name and recording the new revision are atomic.
func (r *Repository) SaveBuildPlan(ctx context.Context, p project.Project, id, op uuid.UUID, expected int, fields projectci.PlanFields, now time.Time) error {
	if !fields.Valid() || expected < 0 || (id == uuid.Nil) != (expected == 0) {
		return projectci.ErrInvalid
	}
	name := strings.ToLower(fields.Name)
	next := BuildPlan{PlanFields: fields, TeamID: p.TeamID, ProjectID: p.ID, ID: id, OperationID: op, CurrentName: &name, Version: expected + 1, UpdatedAt: now}
	if expected == 0 {
		next.ID = op
	} else {
		prev, err := r.currentPlan(ctx, p, id, expected)
		if err != nil {
			return err
		}
		// A revoked grant must not prevent disabling its plan.
		if !fields.Enabled && prev.Grant == fields.Grant && prev.Image == fields.Image && fields.PipelineTemplate == prev.PipelineTemplate {
			next.Target = prev.Target
			next.PipelineDigest = prev.PipelineDigest
		}
	}
	if next.Target == "" {
		if fields.PipelineTemplate != "" {
			next.PipelineDigest = projectci.PipelineDigest()
			if next.PipelineDigest == "" {
				return projectci.ErrNotConfigured
			}
		}
		_, _, path, err := r.dockerDestination(ctx, p, fields.Grant, fields.Image)
		if err != nil {
			return err
		}
		next.Target = path
	}
	if expected != 0 {
		result := r.planQuery(ctx, p).Where("id=? AND version=? AND current_name IS NOT NULL", id, expected).UpdateColumn("current_name", nil)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return projectci.ErrPlanChanged
		}
	}
	err := r.db.WithContext(ctx).Create(&next).Error
	if err != nil && (strings.Contains(err.Error(), "uk_current_plan") || strings.Contains(err.Error(), "project_build_plans.current_name")) {
		return projectci.ErrPlanChanged
	}
	return err
}

func (r *Repository) PlanConfig(ctx context.Context, p project.Project, run uuid.UUID, branch, commit string, sel projectci.PlanSelection) (projectci.Config, error) {
	v, err := r.currentPlan(ctx, p, sel.ID, sel.Version)
	if err != nil {
		return projectci.Config{}, err
	}
	if !v.Enabled {
		return projectci.Config{}, projectci.ErrPlanChanged
	}
	if sel.SnapshotID != "" || os.Getenv("ROCK_SOURCE_ROOT") != "" {
		id, e := uuid.Parse(sel.SnapshotID)
		if e != nil || id == uuid.Nil || os.Getenv("ROCK_SOURCE_ROOT") == "" {
			return projectci.Config{}, projectci.ErrInvalid
		}
		var row gitSnapshotRow
		err = gitSnapshotScope(r.db.WithContext(ctx), p).Where("id=? AND branch=? AND commit_sha=? AND tree_digest=?", id, branch, commit, sel.Tree).Take(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return projectci.Config{}, projectci.ErrInvalid
		}
		if err != nil {
			return projectci.Config{}, err
		}
		_, err = projectci.BindBuildInputs(p, projectci.SourceSnapshot{TeamID: p.TeamID, ProjectID: p.ID, ID: id, Kind: project.SourceGit, Commit: row.Commit, TreeDigest: row.TreeDigest}, []projectci.PlanRevision{{TeamID: v.TeamID, ProjectID: v.ProjectID, PlanID: v.ID, Version: v.Version}})
		if err != nil {
			return projectci.Config{}, err
		}
	}
	cfg, err := r.DockerfileConfig(ctx, p, run, commit, projectci.DockerfileRequest{Context: v.Context, Image: v.Image, Grant: v.Grant, Tree: sel.Tree})
	if err != nil {
		return projectci.Config{}, err
	}
	d := cfg.Dockerfile
	if v.PipelineTemplate != "" {
		if v.PipelineTemplate != projectci.ContainerPipeline || v.PipelineDigest == "" || v.PipelineDigest != projectci.PipelineDigest() || sel.SnapshotID == "" {
			return projectci.Config{}, projectci.ErrPlanChanged
		}
		d.PipelineTemplate, d.PipelineDigest = v.PipelineTemplate, v.PipelineDigest
		cfg.Template = projectci.ContainerPipeline
	}
	d.SnapshotID = sel.SnapshotID
	if !strings.HasPrefix(d.Target, v.Target+":") {
		return projectci.Config{}, projectci.ErrPlanChanged
	}
	d.PlanID, d.PlanName, d.PlanVersion = v.ID.String(), v.Name, v.Version
	return cfg, nil
}
