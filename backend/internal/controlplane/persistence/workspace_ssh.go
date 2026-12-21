package persistence

import (
	"context"
	"encoding/json"

	"rock/internal/controlplane/workspace"
)

func (r *Repository) ListReadyWorkspaces(ctx context.Context) ([]workspace.Workspace, error) {
	var rows []workspaceRow
	if err := r.db.WithContext(ctx).Where("status = ?", workspace.StatusReady).Find(&rows).Error; err != nil {
		return nil, err
	}
	values := make([]workspace.Workspace, 0, len(rows))
	for _, row := range rows {
		w, err := mapWorkspace(row)
		if err != nil {
			return nil, err
		}
		values = append(values, w)
	}
	return values, nil
}
func (r *Repository) SaveWorkspaceSSH(ctx context.Context, w workspace.Workspace, value workspace.Runtime) error {
	w.Runtime.SSHHostKey = value.SSHHostKey
	w.Runtime.SSHKeyFingerprints = value.SSHKeyFingerprints
	data, err := json.Marshal(w.Runtime)
	if err != nil {
		return err
	}
	result := r.db.WithContext(ctx).Model(&workspaceRow{}).Where("id = ? AND version = ? AND status = ?", w.ID.String(), w.Version, workspace.StatusReady).Update("runtime_details", data)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrWorkspaceVersionConflict
	}
	return nil
}
