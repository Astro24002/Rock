package command

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
	"gorm.io/gorm"
	"rock/internal/controlplane/persistence"
)

func TestSSHKeyCommandsArePersonalIdempotentAndAudited(t *testing.T) {
	f, ctx := newEnvironmentFixture(t), context.Background()
	public, _, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	key, err := ssh.NewPublicKey(public)
	require.NoError(t, err)
	input := RegisterSSHKey{Name: "Laptop", PublicKey: string(ssh.MarshalAuthorizedKey(key))}
	before := commandTableCount(t, f.db, "outbox_messages")
	op, err := f.service.RegisterSSHKey(ctx, f.owner, "register", input)
	require.NoError(t, err)
	replay, err := f.service.RegisterSSHKey(ctx, f.owner, "register", input)
	require.NoError(t, err)
	require.Equal(t, op.ID, replay.ID)
	require.Equal(t, before+1, commandTableCount(t, f.db, "outbox_messages"))
	keys, err := f.repo.ListSSHKeys(ctx, f.owner.UserID)
	require.NoError(t, err)
	require.Len(t, keys, 1)
	_, err = f.service.RegisterSSHKey(ctx, f.peer, "duplicate", input)
	require.ErrorIs(t, err, persistence.ErrSSHKeyExists)
	_, err = f.service.RevokeSSHKey(ctx, f.admin, "wrong-owner", RevokeSSHKey{KeyID: keys[0].ID})
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = f.service.RevokeSSHKey(ctx, f.owner, "revoke", RevokeSSHKey{KeyID: keys[0].ID})
	require.NoError(t, err)
	_, err = f.repo.FindSSHKey(ctx, keys[0].Fingerprint)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	keys, err = f.repo.ListSSHKeys(ctx, f.owner.UserID)
	require.NoError(t, err)
	require.Equal(t, "revoked", keys[0].Status)
	_, err = f.service.RegisterSSHKey(ctx, f.owner, uuid.NewString(), RegisterSSHKey{Name: "bad", PublicKey: "-----BEGIN OPENSSH PRIVATE KEY-----"})
	require.ErrorIs(t, err, ErrInvalidCommand)
}
