package persistence

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/repobrowse"
	"rock/internal/controlplane/team"
)

func TestRepositoryBrowserSourceEnforcesProjectMembershipAndCredentialLifecycle(t *testing.T) {
	r, w, now := runtimeFixture(t)
	ctx := context.Background()
	vault, err := credential.NewVault(credential.Keyring{ActiveKeyID: "test", Keys: map[string][]byte{"test": bytes.Repeat([]byte{1}, 32)}, IdempotencyKey: bytes.Repeat([]byte{2}, 32)})
	require.NoError(t, err)
	source := NewRepositoryBrowserSource(r, vault)
	access, err := source.Load(ctx, w.OwnerUserID, w.TeamID, w.ProjectID)
	require.NoError(t, err)
	require.Empty(t, access.Secret)
	_, err = source.Load(ctx, uuid.New(), w.TeamID, w.ProjectID)
	require.ErrorIs(t, err, repobrowse.ErrDenied)
	_, err = source.Load(ctx, w.OwnerUserID, w.TeamID, uuid.New())
	require.ErrorIs(t, err, repobrowse.ErrNotFound)
	otherTeam := seedTeam(t, r.db, "other-repository", team.TeamStatusActive)
	seedMembership(t, r.db, w.OwnerUserID.String(), otherTeam.ID, team.RoleAdmin, team.MembershipStatusActive, now.Add(-time.Hour), nil)
	_, err = source.Load(ctx, w.OwnerUserID, uuid.MustParse(otherTeam.ID), w.ProjectID)
	require.ErrorIs(t, err, repobrowse.ErrNotFound)
	viewer := seedUser(t, r.db, identity.UserStatusActive, "repository-viewer@example.com")
	seedMembership(t, r.db, viewer.ID, w.TeamID.String(), team.RoleViewer, team.MembershipStatusActive, now.Add(-time.Hour), nil)
	m := credential.Metadata{ID: uuid.New(), TeamID: w.TeamID, OwnerUserID: w.OwnerUserID, Ownership: "team", Name: "repository-reader", Kind: credential.GitHTTPS, Endpoint: "https://example.com", Username: "reader", Status: "active", CreatedAt: now}
	envelope, err := vault.Seal(m, "repository-secret")
	require.NoError(t, err)
	op := testOperation(w.OwnerUserID.String(), "repository-credential", now)
	require.NoError(t, r.CreateOperation(ctx, op))
	require.NoError(t, r.CreateCredential(ctx, m, envelope, op.ID))
	_, err = r.UpdateProjectRepositoryCredential(ctx, w.ProjectID, 1, &m.ID, now)
	require.NoError(t, err)
	access, err = source.Load(ctx, uuid.MustParse(viewer.ID), w.TeamID, w.ProjectID)
	require.NoError(t, err)
	require.Equal(t, "repository-secret", string(access.Secret))
	clear(access.Secret)
	// Team-owned access remains valid when the creator leaves; personal access does not.
	require.NoError(t, r.db.Model(&membershipRow{}).Where("user_id = ? AND team_id = ?", w.OwnerUserID.String(), w.TeamID.String()).Update("status", "revoked").Error)
	access, err = source.Load(ctx, uuid.MustParse(viewer.ID), w.TeamID, w.ProjectID)
	require.NoError(t, err)
	clear(access.Secret)
	require.NoError(t, r.RevokeCredential(ctx, w.TeamID, m.ID, w.OwnerUserID, true, now.Add(time.Second)))
	_, err = source.Load(ctx, uuid.MustParse(viewer.ID), w.TeamID, w.ProjectID)
	require.ErrorIs(t, err, repobrowse.ErrCredential)
	require.NoError(t, r.db.Model(&membershipRow{}).Where("user_id = ?", viewer.ID).Update("expires_at", now.Add(-time.Second)).Error)
	_, err = source.Load(ctx, uuid.MustParse(viewer.ID), w.TeamID, w.ProjectID)
	require.ErrorIs(t, err, repobrowse.ErrDenied)
}
