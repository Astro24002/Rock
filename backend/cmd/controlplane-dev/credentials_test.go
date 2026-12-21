package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCredentialKeyringInitializationPreservesKeysAndRefusesReplacementAfterLoss(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "compose.env"), []byte("ROCK_DEV_HOST_GID=1002\n"), 0600))
	require.NoError(t, ensureCredentialKeyring(dir))
	path := filepath.Join(dir, "credential-keyring.json")
	first, err := os.ReadFile(path)
	require.NoError(t, err)
	require.NoError(t, ensureCredentialKeyring(dir))
	again, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, first, again)
	require.NoError(t, os.Remove(path))
	require.ErrorContains(t, ensureCredentialKeyring(dir), "restore the original keyring")
}
