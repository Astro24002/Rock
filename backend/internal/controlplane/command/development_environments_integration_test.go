package command

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"rock/internal/controlplane/authorization"
	"rock/internal/controlplane/devenvironment"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/team"
)

type environmentFixture struct {
	db                 *gorm.DB
	repo               *persistence.Repository
	service            *Service
	now                time.Time
	teamID             uuid.UUID
	owner, peer, admin Actor
}

func newEnvironmentFixture(t *testing.T) environmentFixture {
	t.Helper()
	db, repo := newCommandDB(t)
	now := time.Date(2026, 10, 27, 12, 0, 0, 0, time.UTC)
	f := environmentFixture{db: db, repo: repo, now: now, teamID: seedCommandTeam(t, db, "environment-team")}
	f.service = NewService(repo, authorization.NewService(repo, repo, fixedClock{now}), fixedClock{now})
	f.owner = f.member(t, "owner@example.com", f.teamID, team.RoleDeveloper)
	f.peer = f.member(t, "peer@example.com", f.teamID, team.RoleDeveloper)
	f.admin = f.member(t, "admin@example.com", f.teamID, team.RoleAdmin)
	return f
}

func (f environmentFixture) member(t *testing.T, email string, teamID uuid.UUID, role team.Role) Actor {
	t.Helper()
	userID, membershipID := seedCommandUser(t, f.db, email), uuid.New()
	require.NoError(t, f.repo.CreateMembership(context.Background(), team.Membership{ID: membershipID, UserID: userID, TeamID: teamID, Role: role, Status: team.MembershipStatusActive, EffectiveAt: f.now.Add(-time.Hour), Source: "test", Version: 1, CreatedAt: f.now, UpdatedAt: f.now}))
	actor := teamActor(userID, teamID, membershipID, uuid.NewString())
	actor.Scope.MembershipRole = &role
	return actor
}

func (f environmentFixture) environment(t *testing.T) devenvironment.Environment {
	t.Helper()
	_, err := f.service.CreateDevelopmentEnvironment(context.Background(), f.owner, uuid.NewString(), CreateDevelopmentEnvironment{TeamID: f.teamID, Scope: devenvironment.ScopeUser, Slug: "go-ide"})
	require.NoError(t, err)
	values, err := f.repo.ListDevelopmentEnvironments(context.Background(), f.teamID)
	require.NoError(t, err)
	require.Len(t, values, 1)
	return values[0]
}

func environmentVersionInput(teamID, environmentID uuid.UUID, name, digest string) CreateDevelopmentEnvironmentVersion {
	return CreateDevelopmentEnvironmentVersion{TeamID: teamID, EnvironmentID: environmentID, Name: name, Configuration: devenvironment.Configuration{ImageReference: "registry.example.com/rock/go@sha256:" + strings.Repeat(digest, 64), AITools: []string{"codex", "claude_code", "codex"}, StartupCommand: []string{"/start", "--workspace", "/work dir"}}}
}

func TestDevelopmentEnvironmentCataloguePermissionsAndImmutableVersions(t *testing.T) {
	f, ctx := newEnvironmentFixture(t), context.Background()
	environment := f.environment(t)
	input := environmentVersionInput(f.teamID, environment.ID, "v1", "a")
	op, err := f.service.CreateDevelopmentEnvironmentVersion(ctx, f.owner, "first-version", input)
	require.NoError(t, err)
	replay, err := f.service.CreateDevelopmentEnvironmentVersion(ctx, f.owner, "first-version", input)
	require.NoError(t, err)
	require.Equal(t, op.ID, replay.ID)
	input.ImageReference = "registry.example.com/rock/go@sha256:" + strings.Repeat("b", 64)
	_, err = f.service.CreateDevelopmentEnvironmentVersion(ctx, f.owner, "first-version", input)
	require.ErrorIs(t, err, ErrIdempotencyConflict)
	before := commandTableCount(t, f.db, "outbox_messages")
	failed, err := f.service.CreateDevelopmentEnvironmentVersion(ctx, f.owner, "duplicate-version", input)
	require.ErrorIs(t, err, persistence.ErrDevelopmentEnvironmentVersionExists)
	require.Equal(t, operation.StatusFailed, failed.Status)
	require.Equal(t, before, commandTableCount(t, f.db, "outbox_messages"))

	input.Name = "v2"
	_, err = f.service.CreateDevelopmentEnvironmentVersion(ctx, f.peer, "peer-version", input)
	require.ErrorIs(t, err, ErrDevelopmentEnvironmentOwnerRequired)
	_, err = f.service.CreateDevelopmentEnvironmentVersion(ctx, f.admin, "admin-version", input)
	require.NoError(t, err)
	versions, err := f.repo.ListDevelopmentEnvironmentVersions(ctx, environment.ID)
	require.NoError(t, err)
	require.Len(t, versions, 2)
	for _, version := range versions {
		require.Equal(t, []string{"claude_code", "codex"}, version.AITools)
		require.Equal(t, []string{"/start", "--workspace", "/work dir"}, version.StartupCommand)
		if version.Name == "v1" {
			require.Equal(t, strings.Repeat("a", 64), strings.Split(version.ImageReference, "sha256:")[1])
		}
	}

	otherTeam := seedCommandTeam(t, f.db, "other-team")
	other := f.member(t, "other@example.com", otherTeam, team.RoleDeveloper)
	input.TeamID = otherTeam
	_, err = f.service.CreateDevelopmentEnvironmentVersion(ctx, other, "foreign-version", input)
	require.ErrorIs(t, err, ErrDevelopmentEnvironmentNotFound)
	_, err = f.service.CreateDevelopmentEnvironment(ctx, other, "own-catalogue", CreateDevelopmentEnvironment{TeamID: otherTeam, Scope: devenvironment.ScopeUser, Slug: "go-ide"})
	require.NoError(t, err)
	values, err := f.repo.ListDevelopmentEnvironments(ctx, otherTeam)
	require.NoError(t, err)
	require.Len(t, values, 1)
	require.NotEqual(t, environment.ID, values[0].ID)

	_, err = f.service.CreateDevelopmentEnvironment(ctx, f.admin, "forbidden-platform", CreateDevelopmentEnvironment{Scope: devenvironment.ScopePlatform, Slug: "preset"})
	require.ErrorIs(t, err, authorization.ErrPlatformRoleRequired)
	platformUser := seedCommandUser(t, f.db, "platform@example.com")
	require.NoError(t, f.db.Exec("INSERT INTO platform_role_bindings (id,user_id,role,scope,effective_at,grant_reference,status,version,created_at,updated_at) VALUES (?,?,?,?,?,?,?,?,?,?)", uuid.NewString(), platformUser.String(), "platform_admin", "platform", f.now.Add(-time.Hour), "test", "active", 1, f.now, f.now).Error)
	platform := platformActor(platformUser, "platform-environment")
	_, err = f.service.CreateDevelopmentEnvironment(ctx, platform, "platform-preset", CreateDevelopmentEnvironment{Scope: devenvironment.ScopePlatform, Slug: "preset"})
	require.NoError(t, err)
	values, err = f.repo.ListDevelopmentEnvironments(ctx, otherTeam)
	require.NoError(t, err)
	require.Len(t, values, 2)
	for _, value := range values {
		if value.Scope != devenvironment.ScopePlatform {
			continue
		}
		_, err = f.service.CreateDevelopmentEnvironmentVersion(ctx, platform, "platform-version", environmentVersionInput(uuid.Nil, value.ID, "v1", "c"))
		require.NoError(t, err)
		_, err = f.service.CreateDevelopmentEnvironmentVersion(ctx, f.admin, "team-edit-preset", environmentVersionInput(f.teamID, value.ID, "v2", "d"))
		require.ErrorIs(t, err, ErrDevelopmentEnvironmentNotFound)
	}
}

func TestWorkspacePinsVisibleEnvironmentVersionAndKeepsDirectImageCompatibility(t *testing.T) {
	f, ctx := newEnvironmentFixture(t), context.Background()
	environment := f.environment(t)
	_, err := f.service.CreateDevelopmentEnvironmentVersion(ctx, f.owner, "version-one", environmentVersionInput(f.teamID, environment.ID, "v1", "a"))
	require.NoError(t, err)
	versions, err := f.repo.ListDevelopmentEnvironmentVersions(ctx, environment.ID)
	require.NoError(t, err)
	version := versions[0]
	_, err = f.service.CreateProject(ctx, f.owner, "project", CreateProject{TeamID: f.teamID, Slug: "api", RepositoryURL: "https://example.com/rock/api.git", DefaultBranch: "main"})
	require.NoError(t, err)
	projects, err := f.repo.ListProjects(ctx, f.teamID)
	require.NoError(t, err)
	input := CreateWorkspace{TeamID: f.teamID, ProjectID: projects[0].ID, SourceBranch: "main", SourceCommit: strings.Repeat("a", 40), WorkBranch: "work/first", EnvironmentVersionID: &version.ID}
	op, err := f.service.CreateWorkspace(ctx, f.owner, "workspace", input)
	require.NoError(t, err)
	_, err = f.service.CreateDevelopmentEnvironmentVersion(ctx, f.owner, "version-two", environmentVersionInput(f.teamID, environment.ID, "v2", "b"))
	require.NoError(t, err)
	replay, err := f.service.CreateWorkspace(ctx, f.owner, "workspace", input)
	require.NoError(t, err)
	require.Equal(t, op.ID, replay.ID)
	workspaces, err := f.repo.ListWorkspaces(ctx, f.teamID, projects[0].ID)
	require.NoError(t, err)
	require.Len(t, workspaces, 1)
	require.Equal(t, &version.ID, workspaces[0].EnvironmentVersionID)
	require.Equal(t, version.ImageReference, workspaces[0].ImageReference)

	input.WorkBranch, input.EnvironmentVersionID, input.ImageReference = "work/direct", nil, version.ImageReference
	_, err = f.service.CreateWorkspace(ctx, f.owner, "direct-workspace", input)
	require.NoError(t, err)
	input.EnvironmentVersionID = &version.ID
	_, err = f.service.CreateWorkspace(ctx, f.owner, "ambiguous-workspace", input)
	require.ErrorIs(t, err, ErrInvalidCommand)

	otherTeam := seedCommandTeam(t, f.db, "foreign-environment")
	foreign := devenvironment.Environment{ID: uuid.New(), TeamID: &otherTeam, OwnerUserID: &f.owner.UserID, Scope: devenvironment.ScopeUser, Slug: "foreign", Name: "Foreign", CreatedAt: f.now}
	require.NoError(t, f.repo.CreateDevelopmentEnvironment(ctx, foreign))
	foreignVersion := devenvironment.Version{ID: uuid.New(), EnvironmentID: foreign.ID, Name: "v1", Configuration: version.Configuration, CreatedByUserID: f.owner.UserID, CreatedAt: f.now}
	require.NoError(t, f.repo.CreateDevelopmentEnvironmentVersion(ctx, foreignVersion))
	input.ImageReference, input.EnvironmentVersionID = "", &foreignVersion.ID
	_, err = f.service.CreateWorkspace(ctx, f.owner, "foreign-workspace", input)
	require.ErrorIs(t, err, ErrDevelopmentEnvironmentVersionNotFound)
	workspaces, err = f.repo.ListWorkspaces(ctx, f.teamID, projects[0].ID)
	require.NoError(t, err)
	require.Len(t, workspaces, 2)
}
