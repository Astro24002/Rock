package persistence

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/project"
	"rock/internal/controlplane/repobrowse"
)

func snapshotFixture(t *testing.T) (*Repository, project.Project, uuid.UUID) {
	t.Helper()
	t.Setenv("ROCK_SOURCE_ROOT", t.TempDir())
	db := newTestDB(t)
	require.NoError(t, MigrateGitSnapshotsForTest(db))
	u := seedUser(t, db, "active", "dev@example.com")
	tm := seedTeam(t, db, "dev", "active")
	seedMembership(t, db, u.ID, tm.ID, "developer", "active", time.Now().Add(-time.Hour), nil)
	r := NewRepository(db)
	now := time.Now().UTC()
	p := project.Project{ID: uuid.New(), TeamID: uuid.MustParse(tm.ID), Slug: "example", Name: "Example",
		RepositoryURL: "https://git.example.com/dev.git", DefaultBranch: "main", ConfigVersion: 1, Status: "active", CreatedAt: now, UpdatedAt: now}
	require.NoError(t, r.CreateProject(t.Context(), p))
	return r, p, uuid.MustParse(u.ID)
}

var snapshotCommit = strings.Repeat("a", 40)

func snapshotExport(w io.Writer, path string) (repobrowse.SourceTree, error) {
	tw := tar.NewWriter(w)
	body := []byte("hello")
	if err := tw.WriteHeader(&tar.Header{Name: path, Mode: 0755, Size: 5, Typeflag: tar.TypeReg, Format: tar.FormatPAX}); err != nil {
		return repobrowse.SourceTree{}, err
	}
	if _, err := tw.Write(body); err != nil {
		return repobrowse.SourceTree{}, err
	}
	src := repobrowse.SourceTree{Commit: snapshotCommit, Files: []repobrowse.SourceFile{
		{Path: path, Executable: true, Size: 5, Digest: fmt.Sprintf("sha256:%x", sha256.Sum256(body))},
	}}
	h := sha256.New()
	io.WriteString(h, "rock-source-tree-v1\n")
	if err := json.NewEncoder(h).Encode(src.Files); err != nil {
		return src, err
	}
	src.TreeDigest = fmt.Sprintf("sha256:%x", h.Sum(nil))
	return src, tw.Close()
}

func TestGitSnapshotConcurrentReuse(t *testing.T) {
	r, p, user := snapshotFixture(t)
	ctx := t.Context()
	var calls atomic.Int32
	export := func(w io.Writer) (repobrowse.SourceTree, error) {
		calls.Add(1)
		return snapshotExport(w, "cmd/start")
	}
	type result struct {
		s   GitSnapshot
		err error
	}
	ch := make(chan result, 8)
	for range cap(ch) {
		go func() {
			s, err := r.EnsureGitSnapshot(ctx, p, "main", snapshotCommit, "", user, export)
			ch <- result{s, err}
		}()
	}
	var saved GitSnapshot
	for i := range cap(ch) {
		got := <-ch
		require.NoError(t, got.err)
		if i == 0 {
			saved = got.s
		}
		require.Equal(t, saved, got.s)
	}
	require.Equal(t, int64(5), saved.Size)
	require.Equal(t, 1, saved.FileCount)
	r = NewRepository(r.db)
	list, err := r.GitSnapshots(ctx, p)
	require.NoError(t, err)
	require.Equal(t, []GitSnapshot{saved}, list)
	got, f, err := r.OpenGitSnapshot(ctx, p, saved.ID)
	require.NoError(t, err)
	require.Equal(t, saved, got)
	require.NoError(t, repobrowse.WriteDockerContext(ctx, f, saved.TreeDigest, ".", "cmd/start", io.Discard))
	require.NoError(t, f.Close())
	_, err = r.EnsureGitSnapshot(ctx, p, "main", snapshotCommit, "sha256:"+strings.Repeat("0", 64), user, export)
	require.ErrorIs(t, err, repobrowse.ErrInvalid)
	for _, name := range []string{"source.tar", "manifest.json"} {
		path := filepath.Join(os.Getenv("ROCK_SOURCE_ROOT"), saved.ID.String(), name)
		require.NoError(t, os.Rename(path, path+".old"))
		require.NoError(t, os.Symlink(name+".old", path))
		_, _, err = r.OpenGitSnapshot(ctx, p, saved.ID)
		require.Error(t, err)
		require.NoError(t, os.Remove(path))
		require.NoError(t, os.WriteFile(path, []byte("bad"), 0600))
		_, err = r.EnsureGitSnapshot(ctx, p, "main", snapshotCommit, saved.TreeDigest, user, export)
		require.Error(t, err)
		require.NoError(t, os.Rename(path+".old", path))
	}
	require.Equal(t, int32(1), calls.Load())
}

func TestGitSnapshotReject(t *testing.T) {
	r, p, user := snapshotFixture(t)
	ctx := t.Context()
	root := os.Getenv("ROCK_SOURCE_ROOT")
	for _, path := range []string{"../outside", "/absolute", ".git/config", "src/../main"} {
		_, err := r.EnsureGitSnapshot(ctx, p, "main", snapshotCommit, "", user, func(w io.Writer) (repobrowse.SourceTree, error) {
			return snapshotExport(w, path)
		})
		require.Error(t, err)
	}
	wrong := p
	wrong.TeamID = uuid.New()
	_, err := r.GitSnapshots(ctx, wrong)
	require.Error(t, err)
	_, _, err = r.OpenGitSnapshot(ctx, wrong, uuid.New())
	require.Error(t, err)
	t.Setenv("ROCK_SOURCE_ROOT", "relative")
	_, err = r.EnsureGitSnapshot(ctx, p, "main", snapshotCommit, "", user, func(io.Writer) (repobrowse.SourceTree, error) {
		t.Fatal("export with invalid root")
		return repobrowse.SourceTree{}, nil
	})
	require.Error(t, err)
	t.Setenv("ROCK_SOURCE_ROOT", root)
	_, err = r.EnsureGitSnapshot(ctx, p, "main", snapshotCommit, "", user, func(w io.Writer) (repobrowse.SourceTree, error) {
		require.NoError(t, r.db.Model(&membershipRow{}).Where("user_id = ?", user.String()).Update("role", "viewer").Error)
		return snapshotExport(w, "cmd/start")
	})
	require.ErrorIs(t, err, repobrowse.ErrDenied)
	files, err := os.ReadDir(root)
	require.NoError(t, err)
	require.Empty(t, files)
	list, err := r.GitSnapshots(ctx, p)
	require.NoError(t, err)
	require.Empty(t, list)
}

func TestGitSnapshotScopeAndRecent(t *testing.T) {
	r, p, user := snapshotFixture(t)
	ctx := t.Context()
	export := func(w io.Writer) (repobrowse.SourceTree, error) { return snapshotExport(w, "dir/file") }
	first, err := r.EnsureGitSnapshot(ctx, p, "main", snapshotCommit, "", user, export)
	require.NoError(t, err)
	second, err := r.EnsureGitSnapshot(ctx, p, "Main", snapshotCommit, first.TreeDigest, user, export)
	require.NoError(t, err)
	require.NotEqual(t, first.ID, second.ID)
	for _, otherTeam := range []bool{false, true} {
		other := p
		other.ID = uuid.New()
		if otherTeam {
			other.TeamID = uuid.MustParse(seedTeam(t, r.db, "another", "active").ID)
		} else {
			other.Slug = "another"
			other.RepositoryURL = "https://git.example.com/another.git"
		}
		require.NoError(t, r.CreateProject(ctx, other))
		_, _, err = r.OpenGitSnapshot(ctx, other, first.ID)
		require.ErrorIs(t, err, repobrowse.ErrNotFound)
		list, err := r.GitSnapshots(ctx, other)
		require.NoError(t, err)
		require.Empty(t, list)
		if otherTeam {
			_, err = r.EnsureGitSnapshot(ctx, other, "main", snapshotCommit, "", user, export)
			require.ErrorIs(t, err, repobrowse.ErrDenied)
		}
	}
	var row gitSnapshotRow
	require.NoError(t, r.db.Take(&row, "id = ?", first.ID.String()).Error)
	for i := range 101 {
		row.ID = uuid.New()
		row.Branch = fmt.Sprintf("b%d", i)
		row.CreatedAt = second.CreatedAt.Add(time.Duration(i+1) * time.Second)
		require.NoError(t, r.db.Create(&row).Error)
	}
	list, err := r.GitSnapshots(ctx, p)
	require.NoError(t, err)
	require.Len(t, list, 100)
	require.Equal(t, "b100", list[0].Branch)
	require.Equal(t, "b1", list[99].Branch)
}
