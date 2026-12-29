package persistence

import (
	"context"
	"errors"
	"github.com/go-sql-driver/mysql"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"rock/internal/controlplane/projectci"
)

const workflowDefinitions = "team_workflow_definitions"

func (r *Repository) ListWorkflowDefinitions(ctx context.Context, team uuid.UUID) ([]projectci.WorkflowDefinition, error) {
	rows := []projectci.WorkflowDefinition{}
	err := r.db.WithContext(ctx).Table(workflowDefinitions).Select("name, entrypoint, created_at, version").Where("team_id = ?", team.String()).Order("created_at DESC, name").Find(&rows).Error
	return rows, err
}

func (r *Repository) WorkflowDefinition(ctx context.Context, team uuid.UUID, name string) (projectci.WorkflowDefinition, error) {
	var row projectci.WorkflowDefinition
	err := r.db.WithContext(ctx).Table(workflowDefinitions).Where("team_id = ? AND name = ?", team.String(), name).Take(&row).Error
	return row, err
}

func (r *Repository) CreateWorkflowDefinition(ctx context.Context, record projectci.WorkflowDefinition) error {
	err := r.db.WithContext(ctx).Table(workflowDefinitions).Create(&record).Error
	return workflowWriteError(err)
}

func (r *Repository) UpdateWorkflowDefinition(ctx context.Context, original string, expected int, record projectci.WorkflowDefinition) error {
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Table(workflowDefinitions).
			Where("team_id = ? AND name = ? AND version = ?", record.TeamID, original, expected).
			Updates(map[string]any{"name": record.Name, "manifest": record.Manifest, "entrypoint": record.Entrypoint, "version": gorm.Expr("version + 1")})
		if result.Error == nil && result.RowsAffected == 0 {
			return projectci.ErrConflict
		}
		if result.Error != nil || original == record.Name {
			return workflowWriteError(result.Error)
		}
		return tx.Table("project_ci_configs").Where("team_id = ? AND template = ?", record.TeamID, "team/"+original).
			Updates(map[string]any{"template": "team/" + record.Name, "version": gorm.Expr("version + 1")}).Error
	})
}

func workflowWriteError(err error) error {
	var duplicate *mysql.MySQLError
	if postgresError(err, "23505") || errors.Is(err, gorm.ErrDuplicatedKey) || (errors.As(err, &duplicate) && duplicate.Number == 1062) {
		return projectci.ErrConflict
	}
	return err
}
