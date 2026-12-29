package repobrowse

import (
	"archive/tar"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestExportGitTree(t *testing.T) {
	s, source, root, _ := browserFixture(t)
	dir := filepath.Join(root, "source")
	git := func(args ...string) string { return gitCommand(t, dir, args...) }
	push := func() string {
		git("commit", "-m", "new revision")
		git("push", filepath.Join(root, "private.git"), "main")
		return git("rev-parse", "HEAD")
	}
	export := func(branch, sha string) (SourceTree, []byte, error) {
		var b bytes.Buffer
		v, err := s.ExportGitTree(t.Context(), source.access, branch, sha, &b)
		return v, b.Bytes(), err
	}
	old := git("rev-parse", "HEAD")
	_, _, err := export("main", old)
	require.ErrorIs(t, err, ErrInvalid, "symlink")
	git("rm", "link")
	first := push()
	v, data, err := export("main", first)
	require.NoError(t, err)
	require.Equal(t, first, v.Commit)
	require.Len(t, v.Files, 4)
	require.Regexp(t, `^sha256:[0-9a-f]{64}$`, v.TreeDigest)
	reader := tar.NewReader(bytes.NewReader(data))
	for _, file := range v.Files {
		header, err := reader.Next()
		require.NoError(t, err)
		require.Equal(t, file.Path, header.Name)
		require.Equal(t, file.Size, header.Size)
		content, err := io.ReadAll(reader)
		require.NoError(t, err)
		want, err := os.ReadFile(filepath.Join(dir, file.Path))
		require.NoError(t, err)
		require.Equal(t, want, content)
	}
	_, err = reader.Next()
	require.ErrorIs(t, err, io.EOF)
	var sub bytes.Buffer
	require.NoError(t, WriteDockerContext(t.Context(), bytes.NewReader(data), v.TreeDigest, "docs", "test.html", &sub))
	selected := tar.NewReader(&sub)
	h, err := selected.Next()
	require.NoError(t, err)
	require.Equal(t, "test.html", h.Name)
	_, err = selected.Next()
	require.ErrorIs(t, err, io.EOF)
	for _, dir := range []string{"docs/..", "../docs", "/docs", "docs/", ""} {
		require.ErrorIs(t, WriteDockerContext(t.Context(), bytes.NewReader(data), v.TreeDigest, dir, "test.html", io.Discard), ErrInvalid)
	}
	require.ErrorIs(t, WriteDockerContext(t.Context(), bytes.NewReader(data), v.TreeDigest, "docs", "../README.md", io.Discard), ErrInvalid)
	require.ErrorIs(t, WriteDockerContext(t.Context(), bytes.NewReader(data), v.TreeDigest, "doc", "test.html", io.Discard), ErrNotFound)
	require.NoError(t, WriteDockerContext(t.Context(), bytes.NewReader(data), v.TreeDigest, ".", "README.md", io.Discard))
	bad := bytes.Replace(data, []byte("Current committed"), []byte("Corrupt committed"), 1)
	require.ErrorIs(t, WriteDockerContext(t.Context(), bytes.NewReader(bad), v.TreeDigest, "docs", "test.html", io.Discard), ErrInvalid)
	git("update-index", "--chmod=+x", "README.md")
	second := push()
	newer, _, err := export("main", second)
	require.NoError(t, err)
	require.NotEqual(t, v.TreeDigest, newer.TreeDigest)
	same, again, err := export("main", first)
	require.NoError(t, err)
	require.Equal(t, v, same)
	require.Equal(t, data, again)
	_, _, err = export("feature/test", first)
	require.ErrorIs(t, err, ErrNotFound)
	_, _, err = export("main", first[:8])
	require.ErrorIs(t, err, ErrInvalid)
	_, _, err = export("main", strings.Repeat("f", 40))
	require.ErrorIs(t, err, ErrNotFound)
	git("update-index", "--add", "--cacheinfo", "160000,"+first+",submodule")
	_, _, err = export("main", push())
	require.ErrorIs(t, err, ErrInvalid, "submodule")
	git("update-index", "--force-remove", "submodule")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "pointer"), []byte("version https://git-lfs.github.com/spec/v1\n"), 0600))
	git("add", "pointer")
	_, _, err = export("main", push())
	require.ErrorIs(t, err, ErrInvalid, "unresolved LFS")
}

func TestBuildCandidates(t *testing.T) {
	s, source, root, _ := browserFixture(t)
	dir := filepath.Join(root, "source")
	gitCommand(t, dir, "rm", "link")
	for _, name := range []string{"api", "worker"} {
		require.NoError(t, os.Mkdir(filepath.Join(dir, name), 0700))
		port := "3000/tcp"
		if name == "worker" {
			port = "${PORT}"
		}
		require.NoError(t, os.WriteFile(filepath.Join(dir, name, "Dockerfile"), []byte("FROM base as builder\nEXPOSE 1234\nFROM runtime\nEXPOSE "+port+"\n"), 0600))
	}
	gitCommand(t, dir, "add", ".")
	gitCommand(t, dir, "commit", "-m", "services")
	gitCommand(t, dir, "push", filepath.Join(root, "private.git"), "HEAD:refs/heads/dev")
	sha := gitCommand(t, dir, "rev-parse", "HEAD")
	p := source.access.Project
	items, err := s.Candidates(t.Context(), uuid.New(), p.TeamID, p.ID, "dev", sha)
	require.NoError(t, err)
	require.Equal(t, sha, items.Commit)
	require.Equal(t, []BuildCandidate{{"api", "Dockerfile", 3000}, {"worker", "Dockerfile", 0}}, items.Items)
	_, err = s.Candidates(t.Context(), uuid.New(), p.TeamID, p.ID, "main", sha)
	require.ErrorIs(t, err, ErrNotFound)
	for _, line := range []string{"EXPOSE 0", "EXPOSE 99999", "EXPOSE 53/udp", "EXPOSE 80 81", "EXPOSE 3000\nEXPOSE 3001", "RUN echo \\\nEXPOSE 3000"} {
		require.Zero(t, exposedTCP("FROM runtime\n"+line))
	}
}
