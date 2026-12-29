package main

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/config"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/repobrowse"
)

// Exercise the same read-only project binding as repository synchronization.
// Never log repository contents, remote addresses, or connection errors.
func TestDevGitSourceDrill(t *testing.T) {
	if os.Getenv("ROCK_SOURCE_DRILL") != "rock-dev" || os.Getenv("ROCK_POD_NAMESPACE") != "rock-dev" {
		t.Skip("isolated development drill only")
	}
	team, err := uuid.Parse(os.Getenv("DRILL_TEAM"))
	require.NoError(t, err)
	id, err := uuid.Parse(os.Getenv("DRILL_PROJECT"))
	require.NoError(t, err)
	branch, sha := os.Getenv("DRILL_BRANCH"), os.Getenv("DRILL_COMMIT")
	cfg, err := config.LoadDatabase()
	require.NoError(t, err)
	db, err := openDatabase(cfg)
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	defer sqlDB.Close()
	vault, err := credential.LoadVault(os.Getenv("ROCK_CREDENTIAL_KEYRING_FILE"))
	if err != nil {
		t.Fatal("keyring unavailable")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 75*time.Second)
	defer cancel()
	source := persistence.NewRepositoryBrowserSource(persistence.NewRepository(db), vault)
	a, err := source.SyncAccess(ctx, team, id)
	require.NoError(t, err)
	defer clear(a.Secret)
	file, err := os.CreateTemp(t.TempDir(), "tree-*")
	require.NoError(t, err)
	defer file.Close()
	tree, err := repobrowse.New(source).ExportGitTree(ctx, a, branch, sha, file)
	require.NoError(t, err)
	current, err := source.SyncAccess(ctx, team, id)
	clear(current.Secret)
	require.NoError(t, err)
	require.Equal(t, repobrowse.ConfigKey(a.Project), repobrowse.ConfigKey(current.Project))
	_, err = file.Seek(0, io.SeekStart)
	require.NoError(t, err)
	r := tar.NewReader(file)
	var total int64
	for _, f := range tree.Files {
		h, err := r.Next()
		require.NoError(t, err)
		require.Equal(t, f.Path, h.Name)
		require.Equal(t, f.Size, h.Size)
		hash := sha256.New()
		n, err := io.Copy(hash, r)
		require.NoError(t, err)
		total += n
		require.Equal(t, f.Digest, fmt.Sprintf("sha256:%x", hash.Sum(nil)))
	}
	_, err = r.Next()
	require.ErrorIs(t, err, io.EOF)
	t.Logf("commit=%s files=%d bytes=%d tree=%s", tree.Commit, len(tree.Files), total, tree.TreeDigest)
	contexts := strings.Split(os.Getenv("DRILL_CONTEXTS"), ",")
	require.LessOrEqual(t, len(contexts), 8)
	for _, dir := range contexts {
		_, err = file.Seek(0, io.SeekStart)
		require.NoError(t, err)
		hash := sha256.New()
		require.NoError(t, repobrowse.WriteDockerContext(ctx, file, tree.TreeDigest, dir, "Dockerfile", hash))
		t.Logf("context=%q digest=sha256:%x", dir, hash.Sum(nil))
	}
}
