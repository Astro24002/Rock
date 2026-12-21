package command

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/projectci"
)

func systemArgoAdmin(t *testing.T, f environmentFixture) Actor {
	t.Helper()
	user := seedCommandUser(t, f.db, "argo-platform@example.com")
	require.NoError(t, f.db.Exec("INSERT INTO platform_role_bindings (id,user_id,role,scope,effective_at,grant_reference,status,version,created_at,updated_at) VALUES (?,?,?,?,?,?,?,?,?,?)", uuid.NewString(), user.String(), "platform_admin", "platform", f.now.Add(-time.Hour), "test", "active", 1, f.now, f.now).Error)
	return platformActor(user, "argo-system-test")
}

func TestSystemArgoAdminOnlyEncryptedRotationAndVersion(t *testing.T) {
	f, ctx := newEnvironmentFixture(t), context.Background()
	vault := credentialTestVault(t)
	f.service.WithCredentialVault(vault)
	admin := systemArgoAdmin(t, f)
	input := ConfigureSystemArgo{ServerURL: "https://argo.example.com", Namespace: "ci", Enabled: true, Token: "system-argo-secret"}
	_, err := f.service.ConfigureSystemArgo(ctx, f.admin, "team-admin-denied", input)
	require.Error(t, err)
	op, err := f.service.ConfigureSystemArgo(ctx, admin, "initial", input)
	require.NoError(t, err)
	replay, err := f.service.ConfigureSystemArgo(ctx, admin, "initial", input)
	require.NoError(t, err)
	require.Equal(t, op.ID, replay.ID)
	input.Token = "different-token"
	_, err = f.service.ConfigureSystemArgo(ctx, admin, "initial", input)
	require.ErrorIs(t, err, ErrIdempotencyConflict)
	_, err = f.service.ConfigureSystemArgo(ctx, admin, "stale", input)
	require.ErrorIs(t, err, ErrConcurrentModification)
	c, err := f.repo.FindSystemArgoConfig(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, c.Version)
	require.True(t, c.HasToken)
	var stored struct{ Ciphertext []byte }
	require.NoError(t, f.db.Raw("SELECT ciphertext FROM system_argo_configs").Scan(&stored).Error)
	require.NotContains(t, string(stored.Ciphertext), "system-argo-secret")
	store := persistence.NewProjectCIStore(f.repo, vault)
	in, err := store.SystemArgoInput(ctx)
	require.NoError(t, err)
	require.Equal(t, "system-argo-secret", string(in.Token))
	clear(in.Token)
	input.ExpectedVersion, input.Token, input.Namespace = 1, "", "ci-updated"
	_, err = f.service.ConfigureSystemArgo(ctx, admin, "retain", input)
	require.NoError(t, err)
	in, err = store.SystemArgoInput(ctx)
	require.NoError(t, err)
	require.Equal(t, "system-argo-secret", string(in.Token))
	clear(in.Token)
	input.ExpectedVersion, input.ServerURL = 2, "https://other.example.com"
	_, err = f.service.ConfigureSystemArgo(ctx, admin, "new-address-needs-token", input)
	require.ErrorIs(t, err, projectci.ErrCredential)
	input.Token = "rotated-argo-token"
	_, err = f.service.ConfigureSystemArgo(ctx, admin, "rotate", input)
	require.NoError(t, err)
	in, err = store.SystemArgoInput(ctx)
	require.NoError(t, err)
	require.Equal(t, "rotated-argo-token", string(in.Token))
	clear(in.Token)
	var payloads []string
	require.NoError(t, f.db.Table("operations").Pluck("command_payload", &payloads).Error)
	for _, p := range payloads {
		require.NotContains(t, p, "system-argo-secret")
		require.NotContains(t, p, "rotated-argo-token")
	}
}
