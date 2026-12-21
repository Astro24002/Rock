package persistence

import (
	"context"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"rock/internal/controlplane/projectci"
)

func (r *Repository) ListCISecretRefs(ctx context.Context, team uuid.UUID) ([]projectci.SecretRef, error) {
	refs := []projectci.SecretRef{}
	err := r.db.WithContext(ctx).Where("team_id = ?", team.String()).Order("kind,name").Find(&refs).Error
	return refs, err
}

func (r *Repository) SaveCISecretRef(ctx context.Context, ref projectci.SecretRef) error {
	return workflowWriteError(r.db.WithContext(ctx).Create(&ref).Error)
}

func (r *Repository) DeleteCISecretRef(ctx context.Context, ref projectci.SecretRef) error {
	return r.db.WithContext(ctx).Where("team_id = ? AND kind = ? AND name = ?", ref.TeamID, ref.Kind, ref.Name).Delete(&ref).Error
}

func (r *Repository) RenameCISecretRef(ctx context.Context, ref projectci.SecretRef, original string) error {
	if original == ref.Name {
		return nil
	}
	result := r.db.WithContext(ctx).Model(&ref).Where("team_id = ? AND kind = ? AND name = ?", ref.TeamID, ref.Kind, original).Update("name", ref.Name)
	if result.Error == nil && result.RowsAffected == 0 {
		return gorm.ErrRecordNotFound
	}
	return workflowWriteError(result.Error)
}
