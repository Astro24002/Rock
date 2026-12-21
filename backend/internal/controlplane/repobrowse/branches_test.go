package repobrowse

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestBranchTipsSortedByCommitTimeWithConfiguredMainFirst(t *testing.T) {
	s, source, root, _ := browserFixture(t)
	repo := filepath.Join(root, "private.git")
	tree := gitCommand(t, repo, "rev-parse", "main^{tree}")
	parent := gitCommand(t, repo, "rev-parse", "main")
	for name, day := range map[string]int{"z-newest": 8, "a-oldest": 1, "feature/7": 7, "feature/6": 6, "feature/5": 5, "feature/4": 4, "a-tie": 3, "b-tie": 3} {
		when := fmt.Sprintf("2030-01-%02dT00:00:00Z", day)
		cmd := exec.Command("git", "commit-tree", tree, "-p", parent, "-m", name)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Fixture", "GIT_AUTHOR_EMAIL=fixture@example.com", "GIT_COMMITTER_NAME=Fixture", "GIT_COMMITTER_EMAIL=fixture@example.com", "GIT_AUTHOR_DATE="+when, "GIT_COMMITTER_DATE="+when)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
		gitCommand(t, repo, "update-ref", "refs/heads/"+name, strings.TrimSpace(string(out)))
	}
	ctx := context.Background()
	actor, team, id := uuid.New(), source.access.Project.TeamID, source.access.Project.ID
	view, err := s.Inspect(ctx, actor, team, id, "z-newest")
	require.NoError(t, err)
	names := []string{}
	for _, b := range view.Branches {
		names = append(names, b.Name)
		require.False(t, b.UpdatedAt.IsZero())
	}
	require.Equal(t, []string{"main", "z-newest", "feature/7", "feature/6", "feature/5", "feature/4", "a-tie", "b-tie", "a-oldest", "feature/test"}, names)
	require.Equal(t, "main", view.MainBranch)
	require.Equal(t, "z-newest", view.Branch)
	require.Equal(t, time.Date(2030, 1, 8, 0, 0, 0, 0, time.UTC), view.Branches[1].UpdatedAt)
	require.Equal(t, "z-newest", view.Commits[0].Message)
	file, err := s.Blob(ctx, actor, team, id, view.SnapshotID, "README.md")
	require.NoError(t, err)
	require.Equal(t, "Current committed version\n", file.Content)
	// A configured main may differ from the remote HEAD, but must actually exist.
	source.access.Project.DefaultBranch = "a-oldest"
	view, err = s.Inspect(ctx, actor, team, id, "")
	require.NoError(t, err)
	require.Equal(t, "main", view.DefaultBranch)
	require.Equal(t, "a-oldest", view.MainBranch)
	require.Equal(t, "a-oldest", view.Branches[0].Name)
	source.access.Project.DefaultBranch = "deleted"
	view, err = s.Inspect(ctx, actor, team, id, "")
	require.NoError(t, err)
	require.Equal(t, "main", view.MainBranch)
}
