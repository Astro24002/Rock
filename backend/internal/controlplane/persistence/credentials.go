package persistence

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/team"
)

type credentialRow struct {
	ID          string    `gorm:"type:char(36);primaryKey"`
	OperationID string    `gorm:"type:char(36);not null;uniqueIndex:uk_credentials_operation"`
	TeamID      string    `gorm:"type:char(36);not null;uniqueIndex:uk_credentials_owner_name,priority:1"`
	OwnerUserID string    `gorm:"type:char(36);not null;uniqueIndex:uk_credentials_owner_name,priority:2"`
	Ownership   string    `gorm:"type:varchar(16);not null;default:personal;check:chk_credentials_ownership,ownership = 'personal' OR (ownership = 'team' AND kind IN ('git_https','registry','model_api_key','argo_token'))"`
	Name        string    `gorm:"type:varchar(64);not null;uniqueIndex:uk_credentials_owner_name,priority:3"`
	Kind        string    `gorm:"type:varchar(20);not null;check:chk_credentials_kind,kind IN ('git_https','registry','model_api_key','argo_token')"`
	Endpoint    string    `gorm:"type:varchar(2048);not null"`
	Username    string    `gorm:"type:varchar(200);not null"`
	Status      string    `gorm:"type:varchar(20);not null;check:chk_credentials_state,(status = 'active' AND revoked_at IS NULL AND key_id <> '' AND ciphertext IS NOT NULL) OR (status = 'revoked' AND revoked_at IS NOT NULL AND key_id = '' AND ciphertext IS NULL)"`
	KeyID       string    `gorm:"type:varchar(64);not null"`
	Ciphertext  []byte    `gorm:"type:blob"`
	CreatedAt   time.Time `gorm:"not null"`
	RevokedAt   *time.Time
	Team        teamRow      `gorm:"foreignKey:TeamID;references:ID;constraint:OnUpdate:RESTRICT,OnDelete:RESTRICT"`
	Owner       userRow      `gorm:"foreignKey:OwnerUserID;references:ID;constraint:OnUpdate:RESTRICT,OnDelete:RESTRICT"`
	Operation   operationRow `gorm:"foreignKey:OperationID;references:ID;constraint:OnUpdate:RESTRICT,OnDelete:RESTRICT"`
}

func (credentialRow) TableName() string { return "credentials" }

func (r *Repository) CreateCredential(ctx context.Context, m credential.Metadata, e credential.Envelope, opID uuid.UUID) error {
	if err := m.Validate(); err != nil {
		return err
	}
	if m.Status != "active" || e.KeyID == "" || len(e.Ciphertext) < 29 || opID == uuid.Nil {
		return errors.New("invalid encrypted credential")
	}
	ownership := m.Ownership
	if ownership == "" {
		ownership = "personal"
	}
	row := credentialRow{ID: m.ID.String(), OperationID: opID.String(), TeamID: m.TeamID.String(), OwnerUserID: m.OwnerUserID.String(), Ownership: ownership, Name: m.Name, Kind: string(m.Kind), Endpoint: m.Endpoint, Username: m.Username, Status: m.Status, KeyID: e.KeyID, Ciphertext: e.Ciphertext, CreatedAt: m.CreatedAt}
	err := r.db.WithContext(ctx).Omit("Team", "Owner", "Operation").Create(&row).Error
	if catalogueDuplicate(err, "uk_credentials_owner_name", "credentials.team_id") {
		return credential.ErrNameExists
	}
	return err
}

func (r *Repository) ListCredentials(ctx context.Context, actor, teamID uuid.UUID, now time.Time) ([]credential.Metadata, error) {
	user, err := r.FindUser(ctx, actor)
	if err != nil {
		return nil, err
	}
	if !user.IsActive() {
		return nil, credential.ErrDenied
	}
	member, err := r.FindEffectiveMembership(ctx, actor, teamID, now)
	if errors.Is(err, team.ErrAccessDenied) {
		return nil, credential.ErrDenied
	}
	if err != nil {
		return nil, err
	}
	var rows []credentialRow
	query := r.db.WithContext(ctx).Select("id", "team_id", "owner_user_id", "ownership", "name", "kind", "endpoint", "username", "status", "created_at", "revoked_at").Where("team_id = ?", teamID.String())
	if !member.Membership.Role.Has(team.RoleAdmin) {
		query = query.Where("owner_user_id = ? AND ownership = 'personal'", actor.String())
	}
	if err := query.Order("created_at DESC, id DESC").Find(&rows).Error; err != nil {
		return nil, err
	}
	values := make([]credential.Metadata, 0, len(rows))
	for _, row := range rows {
		id, err := uuid.Parse(row.ID)
		if err != nil {
			return nil, err
		}
		owner, err := uuid.Parse(row.OwnerUserID)
		if err != nil {
			return nil, err
		}
		m := credential.Metadata{ID: id, TeamID: teamID, OwnerUserID: owner, Ownership: row.Ownership, Name: row.Name, Kind: credential.Kind(row.Kind), Endpoint: row.Endpoint, Username: row.Username, Status: row.Status, CreatedAt: row.CreatedAt.UTC(), RevokedAt: row.RevokedAt}
		if m.RevokedAt != nil {
			at := m.RevokedAt.UTC()
			m.RevokedAt = &at
		}
		values = append(values, m)
	}
	return values, nil
}

func (r *Repository) RevokeCredential(ctx context.Context, teamID, id, actor uuid.UUID, admin bool, now time.Time) error {
	query := r.db.WithContext(ctx).Model(&credentialRow{}).Where("id = ? AND team_id = ? AND status = 'active'", id.String(), teamID.String())
	if !admin {
		query = query.Where("owner_user_id = ? AND ownership = 'personal'", actor.String())
	}
	res := query.Updates(map[string]any{"status": "revoked", "revoked_at": now, "key_id": "", "ciphertext": nil})
	if res.Error != nil {
		return res.Error
	}
	if res.RowsAffected != 1 {
		return credential.ErrNotFound
	}
	return nil
}
