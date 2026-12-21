package credential

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/deploymentkey"
)

func testRing() Keyring {
	return Keyring{ActiveKeyID: "key-v1", Keys: map[string][]byte{"key-v1": bytes.Repeat([]byte{1}, 32)}, IdempotencyKey: bytes.Repeat([]byte{2}, 32)}
}

func TestDeploymentKeyEncryptionBindsIdentityAndPublicKey(t *testing.T) {
	vault, err := NewVault(testRing())
	require.NoError(t, err)
	key, seed, err := deploymentkey.Generate(uuid.New(), "test", time.Now())
	require.NoError(t, err)
	defer clear(seed)
	first, err := vault.SealDeploymentKey(key.ID, key.PublicKey, seed)
	require.NoError(t, err)
	second, err := vault.SealDeploymentKey(key.ID, key.PublicKey, seed)
	require.NoError(t, err)
	require.NotEqual(t, first.Ciphertext, second.Ciphertext)
	require.NotContains(t, first.Ciphertext, seed)
	decoded, err := vault.OpenDeploymentKey(key.ID, key.PublicKey, first)
	require.NoError(t, err)
	require.Equal(t, seed, decoded)
	clear(decoded)
	_, err = vault.OpenDeploymentKey(uuid.New(), key.PublicKey, first)
	require.Error(t, err)
	_, err = vault.OpenDeploymentKey(key.ID, key.PublicKey+" ", first)
	require.Error(t, err)
	_, err = vault.SealDeploymentKey(key.ID, key.PublicKey+" ", seed)
	require.Error(t, err)
	corrupt := Envelope{KeyID: first.KeyID, Ciphertext: append([]byte(nil), first.Ciphertext...)}
	corrupt.Ciphertext[0] ^= 1
	_, err = vault.OpenDeploymentKey(key.ID, key.PublicKey, corrupt)
	require.Error(t, err)
	var unavailable *Vault
	_, err = unavailable.SealDeploymentKey(key.ID, key.PublicKey, seed)
	require.ErrorIs(t, err, ErrUnavailable)
}
func testMetadata() Metadata {
	return Metadata{ID: uuid.New(), TeamID: uuid.New(), OwnerUserID: uuid.New(), Name: "git-test", Kind: GitHTTPS, Endpoint: "https://github.com", Username: "developer", Status: "active", CreatedAt: time.Now().UTC()}
}

func TestVaultAuthenticatesMetadataUsesRandomNoncesAndRetainsOldKeys(t *testing.T) {
	ring := testRing()
	vault, err := NewVault(ring)
	require.NoError(t, err)
	m := testMetadata()
	secret := "test-secret-canary-429"
	first, err := vault.Seal(m, secret)
	require.NoError(t, err)
	second, err := vault.Seal(m, secret)
	require.NoError(t, err)
	require.NotEqual(t, first.Ciphertext, second.Ciphertext)
	require.NotContains(t, string(first.Ciphertext), secret)
	plain, err := vault.Open(m, first)
	require.NoError(t, err)
	require.Equal(t, secret, string(plain))
	clear(plain)
	for _, mutate := range []func(*Metadata){func(m *Metadata) { m.ID = uuid.New() }, func(m *Metadata) { m.TeamID = uuid.New() }, func(m *Metadata) { m.OwnerUserID = uuid.New() }, func(m *Metadata) { m.Endpoint = "https://other.example.com" }, func(m *Metadata) { m.Username = "other" }, func(m *Metadata) { m.Name = "other" }} {
		changed := m
		mutate(&changed)
		_, err := vault.Open(changed, first)
		require.EqualError(t, err, "credential decryption failed")
	}
	corrupted := Envelope{KeyID: first.KeyID, Ciphertext: append([]byte(nil), first.Ciphertext...)}
	corrupted.Ciphertext[0] ^= 1
	_, err = vault.Open(m, corrupted)
	require.Error(t, err)
	_, err = vault.Open(m, Envelope{KeyID: "missing", Ciphertext: first.Ciphertext})
	require.Error(t, err)
	digest, err := vault.Commitment([]byte("actor-and-team"), secret)
	require.NoError(t, err)
	ring.ActiveKeyID = "key-v2"
	ring.Keys["key-v2"] = bytes.Repeat([]byte{3}, 32)
	rotated, err := NewVault(ring)
	require.NoError(t, err)
	plain, err = rotated.Open(m, first)
	require.NoError(t, err)
	require.Equal(t, secret, string(plain))
	clear(plain)
	newDigest, err := rotated.Commitment([]byte("actor-and-team"), secret)
	require.NoError(t, err)
	require.Equal(t, digest, newDigest)
	otherDigest, err := rotated.Commitment([]byte("other-team"), secret)
	require.NoError(t, err)
	require.NotEqual(t, digest, otherDigest)
	otherSecret, err := rotated.Commitment([]byte("actor-and-team"), secret+"changed")
	require.NoError(t, err)
	require.NotEqual(t, digest, otherSecret)
	sealed, err := rotated.Seal(m, secret)
	require.NoError(t, err)
	require.Equal(t, "key-v2", sealed.KeyID)
	_, err = vault.Open(m, sealed)
	require.Error(t, err)
	revoked := time.Now().UTC()
	m.Status, m.RevokedAt = "revoked", &revoked
	_, err = rotated.Open(m, first)
	require.ErrorIs(t, err, ErrNotFound)
}

func TestTeamCredentialCannotBeReclassified(t *testing.T) {
	vault, err := NewVault(testRing())
	require.NoError(t, err)
	m := testMetadata()
	m.Ownership = "team"
	sealed, err := vault.Seal(m, "secret")
	require.NoError(t, err)
	plain, err := vault.Open(m, sealed)
	require.NoError(t, err)
	clear(plain)
	m.Ownership = "personal"
	_, err = vault.Open(m, sealed)
	require.Error(t, err)
}

func TestKeyringLoaderRejectsMissingInvalidOrPublicFiles(t *testing.T) {
	v, err := LoadVault("")
	require.NoError(t, err)
	require.Nil(t, v)
	_, err = v.Commitment(nil, "secret")
	require.ErrorIs(t, err, ErrUnavailable)
	_, err = LoadVault("relative.json")
	require.Error(t, err)
	path := filepath.Join(t.TempDir(), "ring.json")
	data, err := json.Marshal(testRing())
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, data, 0600))
	_, err = LoadVault(path)
	require.NoError(t, err)
	require.NoError(t, os.Chmod(path, 0640))
	_, err = LoadVault(path)
	require.NoError(t, err)
	require.NoError(t, os.Chmod(path, 0644))
	_, err = LoadVault(path)
	require.Error(t, err)
	require.NoError(t, os.Chmod(path, 0600))
	require.NoError(t, os.WriteFile(path, append(data, []byte("\n{}")...), 0600))
	_, err = LoadVault(path)
	require.Error(t, err)
	_, err = NewVault(Keyring{})
	require.Error(t, err)
	ring := testRing()
	ring.IdempotencyKey = ring.Keys[ring.ActiveKeyID]
	_, err = NewVault(ring)
	require.Error(t, err)
}

func TestCredentialMetadataRejectsEmbeddedSecretsAndInvalidInputs(t *testing.T) {
	for _, endpoint := range []string{"http://github.com", "https://user:password@github.com", "https://github.com?token=secret", "https://github.com/project", "https://github.com/#secret", "https://example.com:99999", "https://example.com:0"} {
		name, user := "git", "developer"
		require.Error(t, Normalize(&name, GitHTTPS, &endpoint, &user), endpoint)
	}
	name, endpoint, user := " GIT-DEV ", "https://GITHUB.COM:443/", "developer"
	require.NoError(t, Normalize(&name, GitHTTPS, &endpoint, &user))
	require.Equal(t, "https://github.com", endpoint)
	require.Equal(t, "git-dev", name)
	endpoint, user = "https://api.example.com/v1/", ""
	require.NoError(t, Normalize(&name, ModelAPIKey, &endpoint, &user))
	require.Equal(t, "https://api.example.com/v1", endpoint)
	for _, secret := range []string{"", " leading", "trailing ", "line\nbreak", "nul\x00", strings.Repeat("a", 16385)} {
		require.False(t, ValidSecret(secret))
	}
}
