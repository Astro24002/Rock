package command

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/team"
)

func credentialTestVault(t *testing.T) *credential.Vault {
	t.Helper()
	v, err := credential.NewVault(credential.Keyring{ActiveKeyID: "test-v1", Keys: map[string][]byte{"test-v1": bytes.Repeat([]byte{1}, 32)}, IdempotencyKey: bytes.Repeat([]byte{2}, 32)})
	require.NoError(t, err)
	return v
}

func TestCredentialsEncryptSecretsAndKeepAuditsRedactedAndIdempotent(t *testing.T) {
	f, ctx := newEnvironmentFixture(t), context.Background()
	vault := credentialTestVault(t)
	f.service.WithCredentialVault(vault)
	secret := "credential-test-canary-7521"
	input := RegisterCredential{TeamID: f.teamID, Name: "git-personal", Kind: credential.GitHTTPS, Endpoint: "https://github.com", Username: "developer", Secret: secret}
	op, err := f.service.RegisterCredential(ctx, f.owner, "credential-create", input)
	require.NoError(t, err)
	require.Equal(t, operation.StatusSucceeded, op.Status)
	replay, err := f.service.RegisterCredential(ctx, f.owner, "credential-create", input)
	require.NoError(t, err)
	require.Equal(t, op.ID, replay.ID)
	changed := input
	changed.Secret = secret + "changed"
	_, err = f.service.RegisterCredential(ctx, f.owner, "credential-create", changed)
	require.ErrorIs(t, err, ErrIdempotencyConflict)
	_, err = f.service.RegisterCredential(ctx, f.owner, "duplicate-name", input)
	require.ErrorIs(t, err, credential.ErrNameExists)
	values, err := f.repo.ListCredentials(ctx, f.owner.UserID, f.teamID, time.Now().UTC())
	require.NoError(t, err)
	require.Len(t, values, 1)
	m := values[0]
	require.Equal(t, op.ID, m.ID)
	var stored struct {
		KeyID      string
		Ciphertext []byte
	}
	require.NoError(t, f.db.Table("credentials").Where("id = ?", m.ID.String()).Take(&stored).Error)
	plain, err := vault.Open(m, credential.Envelope{KeyID: stored.KeyID, Ciphertext: stored.Ciphertext})
	require.NoError(t, err)
	require.Equal(t, secret, string(plain))
	clear(plain)
	require.NotContains(t, string(stored.Ciphertext), secret)
	require.NotContains(t, string(op.CommandPayload), secret)
	var events []struct{ Payload []byte }
	require.NoError(t, f.db.Table("outbox_messages").Find(&events).Error)
	for _, event := range events {
		require.NotContains(t, string(event.Payload), secret)
	}
	encoded, err := json.Marshal(values)
	require.NoError(t, err)
	require.NotContains(t, string(encoded), secret)
	require.NotContains(t, string(encoded), "ciphertext")
	require.NotContains(t, string(encoded), "key_id")
	require.NotContains(t, string(encoded), "commitment")
	_, err = CanonicalPayload(input)
	require.Error(t, err, "raw secret commands cannot be canonicalized")
	// Revocation remains available when encryption configuration is offline.
	f.service.WithCredentialVault(nil)
	revoked, err := f.service.RevokeCredential(ctx, f.owner, "credential-revoke", RevokeCredential{TeamID: f.teamID, CredentialID: m.ID})
	require.NoError(t, err)
	revokedReplay, err := f.service.RevokeCredential(ctx, f.owner, "credential-revoke", RevokeCredential{TeamID: f.teamID, CredentialID: m.ID})
	require.NoError(t, err)
	require.Equal(t, revoked.ID, revokedReplay.ID)
	stored.KeyID = ""
	stored.Ciphertext = nil
	require.NoError(t, f.db.Table("credentials").Where("id = ?", m.ID.String()).Take(&stored).Error)
	require.Empty(t, stored.KeyID)
	require.Nil(t, stored.Ciphertext)
	values, err = f.repo.ListCredentials(ctx, f.owner.UserID, f.teamID, time.Now().UTC())
	require.NoError(t, err)
	require.Equal(t, "revoked", values[0].Status)
	require.NotNil(t, values[0].RevokedAt)
	f.service.WithCredentialVault(vault)
	replay, err = f.service.RegisterCredential(ctx, f.owner, "credential-create", input)
	require.NoError(t, err)
	require.Equal(t, op.ID, replay.ID)
	values, err = f.repo.ListCredentials(ctx, f.owner.UserID, f.teamID, time.Now().UTC())
	require.NoError(t, err)
	require.Equal(t, "revoked", values[0].Status)
}

func TestCredentialsEnforceTeamOwnershipAndCurrentMembership(t *testing.T) {
	f, ctx := newEnvironmentFixture(t), context.Background()
	f.service.WithCredentialVault(credentialTestVault(t))
	input := RegisterCredential{TeamID: f.teamID, Name: "model", Kind: credential.ModelAPIKey, Endpoint: "https://api.example.com/v1", Secret: "test-model-secret"}
	op, err := f.service.RegisterCredential(ctx, f.owner, "create", input)
	require.NoError(t, err)
	values, err := f.repo.ListCredentials(ctx, f.peer.UserID, f.teamID, time.Now().UTC())
	require.NoError(t, err)
	require.Empty(t, values)
	_, err = f.service.RevokeCredential(ctx, f.peer, "peer-revoke", RevokeCredential{TeamID: f.teamID, CredentialID: op.ID})
	require.ErrorIs(t, err, credential.ErrNotFound)
	otherTeam := seedCommandTeam(t, f.db, "credentials-other")
	foreign := f.member(t, "credential-other@example.com", otherTeam, team.RoleAdmin)
	_, err = f.service.RevokeCredential(ctx, foreign, "foreign-revoke", RevokeCredential{TeamID: otherTeam, CredentialID: op.ID})
	require.ErrorIs(t, err, credential.ErrNotFound)
	values, err = f.repo.ListCredentials(ctx, foreign.UserID, otherTeam, time.Now().UTC())
	require.NoError(t, err)
	require.Empty(t, values)
	_, err = f.repo.ListCredentials(ctx, foreign.UserID, f.teamID, time.Now().UTC())
	require.ErrorIs(t, err, credential.ErrDenied)
	viewer := f.member(t, "credential-viewer@example.com", f.teamID, team.RoleViewer)
	_, err = f.service.RegisterCredential(ctx, viewer, "viewer", input)
	require.Error(t, err)
	values, err = f.repo.ListCredentials(ctx, f.admin.UserID, f.teamID, time.Now().UTC())
	require.NoError(t, err)
	require.Len(t, values, 1)
	_, err = f.service.RevokeCredential(ctx, f.admin, "admin-revoke", RevokeCredential{TeamID: f.teamID, CredentialID: op.ID})
	require.NoError(t, err)
	require.NoError(t, f.db.Table("team_memberships").Where("user_id = ?", f.owner.UserID.String()).Update("status", team.MembershipStatusRevoked).Error)
	_, err = f.service.RegisterCredential(ctx, f.owner, "revoked-member", input)
	require.Error(t, err)
	_, err = f.repo.ListCredentials(ctx, f.owner.UserID, f.teamID, time.Now().UTC())
	require.ErrorIs(t, err, credential.ErrDenied)
}

func TestCredentialRegistrationRequiresEncryptionAndRejectsBodySecretsInMetadata(t *testing.T) {
	f, ctx := newEnvironmentFixture(t), context.Background()
	input := RegisterCredential{TeamID: f.teamID, Name: "git", Kind: credential.GitHTTPS, Endpoint: "https://github.com", Username: "dev", Secret: "test-secret"}
	_, err := f.service.RegisterCredential(ctx, f.owner, "disabled", input)
	require.ErrorIs(t, err, credential.ErrUnavailable)
	f.service.WithCredentialVault(credentialTestVault(t))
	input.Endpoint = "https://dev:token@github.com"
	_, err = f.service.RegisterCredential(ctx, f.owner, "invalid", input)
	require.ErrorIs(t, err, ErrInvalidCommand)
	_, err = f.service.RevokeCredential(ctx, f.owner, "no-such", RevokeCredential{TeamID: f.teamID, CredentialID: uuid.New()})
	require.ErrorIs(t, err, credential.ErrNotFound)
}
