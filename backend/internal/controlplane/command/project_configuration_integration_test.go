package command

import (
	"context"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/authorization"
	"rock/internal/controlplane/devenvironment"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/team"
)

func TestProjectDefaultEnvironmentPinsWorkspaceAndUsesOptimisticConfiguration(t *testing.T) {
	f, ctx := newEnvironmentFixture(t), context.Background()
	environment := f.environment(t)
	for _, value := range []struct{ name, digest string }{{"v1", "a"}, {"v2", "b"}} {
		_, err := f.service.CreateDevelopmentEnvironmentVersion(ctx, f.owner, uuid.NewString(), environmentVersionInput(f.teamID, environment.ID, value.name, value.digest))
		require.NoError(t, err)
	}
	versions, err := f.repo.ListDevelopmentEnvironmentVersions(ctx, environment.ID)
	require.NoError(t, err)
	byName := map[string]devenvironment.Version{}
	for _, version := range versions {
		byName[version.Name] = version
	}
	v1, v2 := byName["v1"], byName["v2"]
	_, err = f.service.CreateProject(ctx, f.owner, "project", CreateProject{TeamID: f.teamID, Slug: "api", RepositoryURL: "https://example.com/rock/api.git"})
	require.NoError(t, err)
	projects, err := f.repo.ListProjects(ctx, f.teamID)
	require.NoError(t, err)
	p := projects[0]
	require.Equal(t, 1, p.ConfigVersion)
	require.Nil(t, p.DefaultEnvironmentVersionID)
	input := CreateWorkspace{TeamID: f.teamID, ProjectID: p.ID, SourceBranch: "main", SourceCommit: strings.Repeat("a", 40), WorkBranch: "work/inherited"}
	missing, err := f.service.CreateWorkspace(ctx, f.owner, "missing-default", input)
	require.ErrorIs(t, err, ErrProjectDefaultEnvironmentRequired)
	require.Equal(t, operation.StatusFailed, missing.Status)
	update := UpdateProjectDefaultEnvironment{TeamID: f.teamID, ProjectID: p.ID, ExpectedVersion: 1, EnvironmentVersionID: &v1.ID}
	before := commandTableCount(t, f.db, "outbox_messages")
	publisher := f.member(t, "publisher@example.com", f.teamID, team.RoleRelease)
	_, err = f.service.UpdateProjectDefaultEnvironment(ctx, publisher, "forbidden", update)
	require.ErrorIs(t, err, authorization.ErrTeamDeveloperRequired)
	op, err := f.service.UpdateProjectDefaultEnvironment(ctx, f.owner, "default-v1", update)
	require.NoError(t, err)
	require.Equal(t, before+1, commandTableCount(t, f.db, "outbox_messages"))
	inherited, err := f.service.CreateWorkspace(ctx, f.owner, "inherited", input)
	require.NoError(t, err)
	update.ExpectedVersion, update.EnvironmentVersionID = 2, &v2.ID
	_, err = f.service.UpdateProjectDefaultEnvironment(ctx, f.admin, "default-v2", update)
	require.NoError(t, err)
	replay, err := f.service.UpdateProjectDefaultEnvironment(ctx, f.owner, "default-v1", UpdateProjectDefaultEnvironment{TeamID: f.teamID, ProjectID: p.ID, ExpectedVersion: 1, EnvironmentVersionID: &v1.ID})
	require.NoError(t, err)
	require.Equal(t, op.ID, replay.ID)
	replay, err = f.service.CreateWorkspace(ctx, f.owner, "inherited", input)
	require.NoError(t, err)
	require.Equal(t, inherited.ID, replay.ID)
	before = commandTableCount(t, f.db, "outbox_messages")
	stale, err := f.service.UpdateProjectDefaultEnvironment(ctx, f.admin, "stale", update)
	require.ErrorIs(t, err, ErrConcurrentModification)
	require.Equal(t, CodeConcurrentModification, stale.ErrorCode)
	require.Equal(t, before, commandTableCount(t, f.db, "outbox_messages"))
	input.WorkBranch, input.EnvironmentVersionID = "work/override", &v1.ID
	_, err = f.service.CreateWorkspace(ctx, f.owner, "override", input)
	require.NoError(t, err)
	input.WorkBranch, input.EnvironmentVersionID = "work/latest-default", nil
	_, err = f.service.CreateWorkspace(ctx, f.owner, "latest-default", input)
	require.NoError(t, err)
	update.ExpectedVersion, update.EnvironmentVersionID = 3, nil
	_, err = f.service.UpdateProjectDefaultEnvironment(ctx, f.admin, "clear-default", update)
	require.NoError(t, err)
	p, err = f.repo.FindProject(ctx, p.ID)
	require.NoError(t, err)
	require.Equal(t, 4, p.ConfigVersion)
	require.Nil(t, p.DefaultEnvironmentVersionID)
	workspaces, err := f.repo.ListWorkspaces(ctx, f.teamID, p.ID)
	require.NoError(t, err)
	require.Len(t, workspaces, 3)
	for _, value := range workspaces {
		expected := v1
		if value.WorkBranch == "work/latest-default" {
			expected = v2
		}
		require.Equal(t, &expected.ID, value.EnvironmentVersionID)
		require.Equal(t, expected.ImageReference, value.ImageReference)
	}
	input.WorkBranch = "work/after-clear"
	_, err = f.service.CreateWorkspace(ctx, f.owner, "after-clear", input)
	require.ErrorIs(t, err, ErrProjectDefaultEnvironmentRequired)
	_, err = f.service.UpdateProjectDefaultEnvironment(ctx, f.owner, "default-v1", update)
	require.ErrorIs(t, err, ErrIdempotencyConflict)
}

func TestProjectDefaultEnvironmentRejectsForeignResourcesAndAcceptsPlatformPreset(t *testing.T) {
	f, ctx := newEnvironmentFixture(t), context.Background()
	_, err := f.service.CreateProject(ctx, f.owner, "project", CreateProject{TeamID: f.teamID, Slug: "api", RepositoryURL: "https://example.com/rock/api.git"})
	require.NoError(t, err)
	projects, err := f.repo.ListProjects(ctx, f.teamID)
	require.NoError(t, err)
	otherTeam := seedCommandTeam(t, f.db, "foreign-default")
	other := f.member(t, "other-admin@example.com", otherTeam, team.RoleAdmin)
	environment := devenvironment.Environment{ID: uuid.New(), TeamID: &otherTeam, OwnerUserID: &other.UserID, Scope: devenvironment.ScopeUser, Slug: "foreign", Name: "Foreign", CreatedAt: f.now}
	require.NoError(t, f.repo.CreateDevelopmentEnvironment(ctx, environment))
	version := devenvironment.Version{ID: uuid.New(), EnvironmentID: environment.ID, Name: "v1", Configuration: environmentVersionInput(otherTeam, environment.ID, "v1", "a").Configuration, CreatedByUserID: other.UserID, CreatedAt: f.now}
	require.NoError(t, version.Configuration.Normalize())
	require.NoError(t, f.repo.CreateDevelopmentEnvironmentVersion(ctx, version))
	input := UpdateProjectDefaultEnvironment{TeamID: f.teamID, ProjectID: projects[0].ID, ExpectedVersion: 1, EnvironmentVersionID: &version.ID}
	before := commandTableCount(t, f.db, "outbox_messages")
	_, err = f.service.UpdateProjectDefaultEnvironment(ctx, f.admin, "foreign-version", input)
	require.ErrorIs(t, err, ErrDevelopmentEnvironmentVersionNotFound)
	input.TeamID = otherTeam
	_, err = f.service.UpdateProjectDefaultEnvironment(ctx, other, "foreign-project", input)
	require.ErrorIs(t, err, ErrProjectNotFound)
	require.Equal(t, before, commandTableCount(t, f.db, "outbox_messages"))
	input.TeamID = f.teamID
	missingID := uuid.New()
	input.EnvironmentVersionID = &missingID
	_, err = f.service.UpdateProjectDefaultEnvironment(ctx, f.admin, "missing-version", input)
	require.ErrorIs(t, err, ErrDevelopmentEnvironmentVersionNotFound)
	environment.ID, environment.TeamID, environment.OwnerUserID, environment.Scope = uuid.New(), nil, nil, devenvironment.ScopePlatform
	require.NoError(t, f.repo.CreateDevelopmentEnvironment(ctx, environment))
	version.ID, version.EnvironmentID = uuid.New(), environment.ID
	require.NoError(t, f.repo.CreateDevelopmentEnvironmentVersion(ctx, version))
	input.EnvironmentVersionID = &version.ID
	_, err = f.service.UpdateProjectDefaultEnvironment(ctx, f.admin, "preset", input)
	require.NoError(t, err)
	p, err := f.repo.FindProject(ctx, input.ProjectID)
	require.NoError(t, err)
	require.Equal(t, &version.ID, p.DefaultEnvironmentVersionID)
	viewer := f.member(t, "viewer@example.com", f.teamID, team.RoleViewer)
	input.ExpectedVersion, input.EnvironmentVersionID = 2, nil
	_, err = f.service.UpdateProjectDefaultEnvironment(ctx, viewer, "viewer-denied", input)
	require.ErrorIs(t, err, authorization.ErrTeamDeveloperRequired)
	platformUser := seedCommandUser(t, f.db, "project-platform@example.com")
	require.NoError(t, f.db.Exec("INSERT INTO platform_role_bindings (id,user_id,role,scope,effective_at,grant_reference,status,version,created_at,updated_at) VALUES (?,?,?,?,?,?,?,?,?,?)", uuid.NewString(), platformUser.String(), "platform_admin", "platform", f.now, "test", "active", 1, f.now, f.now).Error)
	_, err = f.service.UpdateProjectDefaultEnvironment(ctx, platformActor(platformUser, "platform-default"), "platform-clear", input)
	require.ErrorIs(t, err, authorization.ErrTeamDeveloperRequired)
	_, err = f.service.UpdateProjectDefaultEnvironment(ctx, f.owner, "developer-clear", input)
	require.NoError(t, err)
	p, err = f.repo.FindProject(ctx, input.ProjectID)
	require.NoError(t, err)
	require.Nil(t, p.DefaultEnvironmentVersionID)
	require.Equal(t, 3, p.ConfigVersion)
}
