package persistence

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/team"
)

func (r *Repository) FindUsableRegistryCredential(ctx context.Context, teamID, id uuid.UUID, image string, now time.Time) (credential.Metadata, error) {
	var row credentialRow
	err := r.db.WithContext(ctx).Select("id", "team_id", "owner_user_id", "name", "kind", "endpoint", "username", "status", "created_at").Where("id = ? AND team_id = ? AND status = 'active' AND kind = 'registry'", id.String(), teamID.String()).First(&row).Error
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
	m := credential.Metadata{ID: id, TeamID: teamID, OwnerUserID: owner, Name: row.Name, Kind: credential.Registry, Endpoint: row.Endpoint, Username: row.Username, Status: row.Status, CreatedAt: row.CreatedAt.UTC()}
	if !credential.MatchesRegistryImage(m, image) {
		return credential.Metadata{}, credential.ErrNotFound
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
