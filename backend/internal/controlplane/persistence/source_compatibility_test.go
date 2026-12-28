package persistence

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"

	"rock/internal/controlplane/artifact"
	"rock/internal/controlplane/project"
	"rock/internal/controlplane/team"
)

// The two cases run against different disposable databases in drill-source-ci.sh.
func TestSourceLegacySeedMariaDB(t *testing.T) {
	r, _ := drillDB(t)
	var count int64
	require.NoError(t, r.db.Model(&teamRow{}).Count(&count).Error)
	require.Zero(t, count)
	tid := uuid.MustParse(seedTeam(t, r.db, "source-compat", team.TeamStatusActive).ID)
	p := artifactProject(t, r.db, tid, "R26001")
	claim, result := projectBuild(t, r.db, p, strings.Repeat("a", 40))
	now := time.Now().UTC().Truncate(time.Microsecond)
	require.NoError(t, r.ObserveProjectCI(context.Background(), claim, result, now, now))
	projectBuild(t, r.db, p, strings.Repeat("b", 40))
}

func TestSourceLegacyRestoreMariaDB(t *testing.T) {
	r, _ := drillDB(t)
	ctx := context.Background()
	var row projectRow
	require.NoError(t, r.db.Where("project_number = ?", "R26001").Take(&row).Error)
	p, err := r.FindProject(ctx, uuid.MustParse(row.ID))
	require.NoError(t, err)
	require.Equal(t, project.SourceGit, p.SourceKind())
	require.Equal(t, "https://git.example/R26001", p.RepositoryURL)
	require.Equal(t, "main", p.DefaultBranch)
	runs, err := r.ListProjectCIRuns(ctx, p.TeamID, p.ID)
	require.NoError(t, err)
	require.Len(t, runs, 2)
	byStatus := map[string]string{}
	for _, run := range runs {
		require.Equal(t, p.RepositoryURL, run.RepositoryURL)
		require.Equal(t, "team/publish", run.Configuration.Template)
		byStatus[run.Status] = run.Commit
	}
	require.Equal(t, map[string]string{"succeeded": strings.Repeat("a", 40), "running": strings.Repeat("b", 40)}, byStatus)
	q := artifact.Query{TeamID: p.TeamID, ProjectID: p.ID, Limit: 10}
	origins, err := r.ProjectOrigins(ctx, q)
	require.NoError(t, err)
	require.Len(t, origins.Origins, 1)
	origin := origins.Origins[0]
	run, err := r.FindProjectCIRun(ctx, uuid.MustParse(origin.RunID))
	require.NoError(t, err)
	require.Equal(t, byStatus["succeeded"], origin.CommitSHA)
	require.Equal(t, run.Commit, origin.CommitSHA)
	q.TeamID = uuid.New()
	other, err := r.ProjectOrigins(ctx, q)
	require.NoError(t, err)
	require.Empty(t, other.Origins)
}
