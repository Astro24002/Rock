package command

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/credential"
)

func TestDeploymentKeyLifecycle(t *testing.T) {
	f, ctx := newEnvironmentFixture(t), context.Background()
	user := seedCommandUser(t, f.db, "platform@example.com")
	require.NoError(t, f.db.Exec("INSERT INTO platform_role_bindings (id,user_id,role,scope,effective_at,grant_reference,status,version,created_at,updated_at) VALUES (?,?,?,?,?,?,?,?,?,?)", uuid.NewString(), user.String(), "platform_admin", "platform", f.now.Add(-time.Hour), "test", "active", 1, f.now, f.now).Error)
	vault, err := credential.NewVault(credential.Keyring{ActiveKeyID: "test", Keys: map[string][]byte{"test": bytes.Repeat([]byte{1}, 32)}, IdempotencyKey: bytes.Repeat([]byte{2}, 32)})
	require.NoError(t, err)
	f.service.WithCredentialVault(vault)
	actor := platformActor(user, "deployment-key-test")
	op, err := f.service.GenerateDeploymentKey(ctx, actor, "create", GenerateDeploymentKey{Name: "repo key"})
	require.NoError(t, err)
	replay, err := f.service.GenerateDeploymentKey(ctx, actor, "create", GenerateDeploymentKey{Name: "repo key"})
	require.NoError(t, err)
	require.Equal(t, op.ID, replay.ID)
	values, err := f.repo.ListDeploymentKeys(ctx)
	require.NoError(t, err)
	require.Len(t, values, 1)
	require.Equal(t, op.ID, values[0].ID)
	var stored struct{ Ciphertext []byte }
	require.NoError(t, f.db.Raw("SELECT ciphertext FROM deployment_keys WHERE id = ?", op.ID.String()).Scan(&stored).Error)
	seed, err := vault.OpenDeploymentKey(op.ID, values[0].PublicKey, credential.Envelope{KeyID: "test", Ciphertext: stored.Ciphertext})
	require.NoError(t, err)
	clear(seed)
	_, err = f.service.RevokeDeploymentKey(ctx, actor, "revoke", RevokeDeploymentKey{KeyID: op.ID})
	require.NoError(t, err)
	var count int64
	require.NoError(t, f.db.Raw("SELECT count(*) FROM deployment_keys WHERE id = ? AND ciphertext IS NULL AND key_id IS NULL AND status = 'revoked'", op.ID.String()).Scan(&count).Error)
	require.EqualValues(t, 1, count)
	_, err = f.service.GenerateDeploymentKey(ctx, f.owner, "denied", GenerateDeploymentKey{Name: "other"})
	require.Error(t, err)
}
