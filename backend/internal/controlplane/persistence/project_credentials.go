package persistence

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/project"
	"rock/internal/controlplane/team"
)

func (r *Repository) FindUsableProjectGitCredential(ctx context.Context, teamID, id uuid.UUID, repository string, now time.Time) (credential.Metadata, error) {
	var row credentialRow
	err := r.db.WithContext(ctx).Select("id", "team_id", "owner_user_id", "ownership", "name", "kind", "endpoint", "username", "status", "created_at").Where("id = ? AND team_id = ? AND status = 'active' AND kind = 'git_https'", id.String(), teamID.String()).First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return credential.Metadata{}, credential.ErrNotFound
	}
	if err != nil {
		return credential.Metadata{}, err
	}
	owner, err := uuid.Parse(row.OwnerUserID)
	if err != nil {
		return credential.Metadata{}, err
	}
	m := credential.Metadata{ID: id, TeamID: teamID, OwnerUserID: owner, Ownership: row.Ownership, Name: row.Name, Kind: credential.Kind(row.Kind), Endpoint: row.Endpoint, Username: row.Username, Status: row.Status, CreatedAt: row.CreatedAt.UTC()}
	if !credential.MatchesGitRepository(m, repository) {
		return credential.Metadata{}, credential.ErrNotFound
	}
	if m.Ownership == "team" {
		return m, nil
	}
	u, err := r.FindUser(ctx, owner)
	if err != nil {
		return credential.Metadata{}, err
	}
	member, err := r.FindEffectiveMembership(ctx, owner, teamID, now)
	if errors.Is(err, team.ErrAccessDenied) || (err == nil && (!u.IsActive() || !member.Membership.Role.CanDevelop())) {
		return credential.Metadata{}, credential.ErrNotFound
	}
	if err != nil {
		return credential.Metadata{}, err
	}
	return m, nil
}

func (r *Repository) UpdateProjectRepositoryCredential(ctx context.Context, id uuid.UUID, version int, credentialID *uuid.UUID, now time.Time) (project.Project, error) {
	result := r.db.WithContext(ctx).Model(&projectRow{}).Where("id = ? AND config_version = ?", id.String(), version).Updates(map[string]any{"repository_credential_id": uuidStringPointer(credentialID), "config_version": version + 1, "updated_at": now.UTC()})
	if result.Error != nil {
		return project.Project{}, result.Error
	}
	if result.RowsAffected != 1 {
		return project.Project{}, ErrProjectConfigVersionConflict
	}
	return r.FindProject(ctx, id)
}
