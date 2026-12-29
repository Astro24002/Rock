package httpapi

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/project"
	"rock/internal/controlplane/projectci"
	"rock/internal/controlplane/team"
)

type logFixture struct {
	ProjectCIQueries
	ProjectCICommands
	ProjectCIAccess
	project project.Project
	run     projectci.Run
	token   []byte
	read    uuid.UUID
	options projectci.LogOptions
}

func (f *logFixture) FindProject(context.Context, uuid.UUID) (project.Project, error) {
	return f.project, nil
}
func (f *logFixture) FindProjectCIRun(context.Context, uuid.UUID) (projectci.Run, error) {
	return f.run, nil
}
func (f *logFixture) LoadProjectCIInput(context.Context, uuid.UUID) (projectci.Input, error) {
	f.token = []byte("token")
	return projectci.Input{Run: f.run, Token: f.token}, nil
}
func (f *logFixture) Logs(_ context.Context, in projectci.Input) (string, error) {
	f.read = in.Run.ID
	f.options = in.LogOptions
	return "build output", nil
}

func TestNativeLogOptions(t *testing.T) {
	for _, q := range []string{"step=publish&tail=500", "step=other", "step=build&step=publish", "tail=0", "tail=no", "tail=2000", "pod=server", "container=wait"} {
		t.Run(q, func(t *testing.T) {
			c, w := deliveryContext(team.RoleDeveloper, "GET", "")
			c.Request.URL.RawQuery = q
			p := project.Project{ID: uuid.New(), TeamID: *scopeFrom(c).ActiveTeamID, Status: project.StatusActive}
			f := &logFixture{project: p, run: projectci.Run{ID: uuid.New(), ProjectID: p.ID, TeamID: p.TeamID, Configuration: projectci.Config{Dockerfile: &projectci.DockerfileBuild{}}}}
			f.run.Status = "running"
			c.AddParam("project_id", p.ID.String())
			c.AddParam("run_id", f.run.ID.String())
			h := handlers{projectCIQueries: f, projectCICommands: f, projectCIAccess: f, ciLogReader: f}
			h.projectCILogs(c)
			if q == "step=publish&tail=500" {
				require.Equal(t, 200, w.Code)
				require.Equal(t, projectci.LogOptions{Step: "publish", Tail: 500}, f.options)
				require.Contains(t, w.Body.String(), `"status":"running"`)
			} else {
				require.Equal(t, 400, w.Code)
				require.Nil(t, f.token)
			}
		})
	}
}

func TestCIReadLogsWithoutArgoConfigurationClient(t *testing.T) {
	for _, otherTeam := range []bool{false, true} {
		c, w := deliveryContext(team.RoleDeveloper, "GET", "")
		p := project.Project{ID: uuid.New(), TeamID: *scopeFrom(c).ActiveTeamID, Status: project.StatusActive}
		f := &logFixture{project: p, run: projectci.Run{ID: uuid.New(), ProjectID: p.ID, TeamID: p.TeamID}}
		if otherTeam {
			f.run.TeamID = uuid.New()
		}
		c.AddParam("project_id", p.ID.String())
		c.AddParam("run_id", f.run.ID.String())
		h := handlers{projectCIQueries: f, projectCICommands: f, projectCIAccess: f, ciLogReader: f}
		h.projectCILogs(c)
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		if otherTeam {
			require.Equal(t, 404, w.Code)
			require.Nil(t, f.token)
			require.Equal(t, uuid.Nil, f.read)
		} else {
			require.Equal(t, 200, w.Code)
			require.Contains(t, w.Body.String(), "build output")
			require.Equal(t, f.run.ID, f.read)
			require.Equal(t, make([]byte, 5), f.token)
		}
	}
}
