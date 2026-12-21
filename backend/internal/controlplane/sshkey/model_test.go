package sshkey

import (
	"crypto/ed25519"
	"crypto/rand"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
)

func TestNormalizeRejectsOptionsMultipleKeysAndPrivateMaterial(t *testing.T) {
	public, private, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	key, err := ssh.NewPublicKey(public)
	require.NoError(t, err)
	raw := string(ssh.MarshalAuthorizedKey(key))
	normalized, fingerprint, err := Normalize(raw)
	require.NoError(t, err)
	require.Equal(t, ssh.FingerprintSHA256(key), fingerprint)
	withComment, _, err := Normalize(normalized + " laptop")
	require.NoError(t, err)
	require.Equal(t, normalized, withComment)
	block, err := ssh.MarshalPrivateKey(private, "")
	require.NoError(t, err)
	for _, bad := range []string{"restrict " + raw, raw + raw, "ssh-dss AAAA", string(block.Bytes)} {
		_, _, err := Normalize(bad)
		require.ErrorIs(t, err, ErrInvalid)
	}
}
