package command

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/project"
	"rock/internal/controlplane/repobrowse"
	"rock/internal/controlplane/team"
	"rock/internal/controlplane/workspaceruntime"
)

func TestProjectWithoutGit(t *testing.T) {
	f, ctx := newEnvironmentFixture(t), context.Background()
	for _, name := range []string{"first", "second"} {
		input := CreateProject{TeamID: f.teamID, Name: name}
		op, err := f.service.CreateProject(ctx, f.owner, name, input)
		require.NoError(t, err)
		replay, err := f.service.CreateProject(ctx, f.owner, name, input)
		require.NoError(t, err)
		require.Equal(t, op.ID, replay.ID)
	}
	items, err := f.repo.ListProjects(ctx, f.teamID)
	require.NoError(t, err)
	require.Len(t, items, 2)
	require.NotEqual(t, items[0].Number, items[1].Number)
	for _, p := range items {
		require.NotEmpty(t, p.Number)
		require.Equal(t, project.SourceNone, p.SourceKind())
		require.Empty(t, p.RepositoryURL)
		require.Empty(t, p.DefaultBranch)
		_, err = persistence.NewRepositoryBrowserSource(f.repo, nil).SyncAccess(ctx, f.teamID, p.ID)
		require.ErrorIs(t, err, repobrowse.ErrNotFound)
	}
	_, err = f.service.CreateWorkspace(ctx, f.owner, "workspace", CreateWorkspace{TeamID: f.teamID, ProjectID: items[0].ID,
		SourceBranch: "main", SourceCommit: strings.Repeat("a", 40), WorkBranch: "work/test", ImageReference: "registry.example.com/dev@sha256:" + strings.Repeat("b", 64)})
	require.ErrorIs(t, err, ErrInvalidCommand)
	for _, cmd := range []CreateProject{
		{TeamID: f.teamID, Name: "no repository", DefaultBranch: "main"},
		{TeamID: f.teamID, Name: "invalid repository", RepositoryURL: "invalid"},
	} {
		require.Error(t, cmd.Normalize())
	}
}

func TestProjectGitBindingRequiresOwnerGrantAndPinsWorkspace(t *testing.T) {
	f, ctx := newEnvironmentFixture(t), context.Background()
	vault := credentialTestVault(t)
	f.service.WithCredentialVault(vault)
	_, err := f.service.CreateProject(ctx, f.owner, "project", CreateProject{TeamID: f.teamID, Slug: "private", RepositoryURL: "https://example.com/rock/private.git"})
	require.NoError(t, err)
	projects, err := f.repo.ListProjects(ctx, f.teamID)
	require.NoError(t, err)
	p := projects[0]
	register := func(actor Actor, name, endpoint string) uuid.UUID {
		op, err := f.service.RegisterCredential(ctx, actor, uuid.NewString(), RegisterCredential{TeamID: f.teamID, Name: name, Kind: credential.GitHTTPS, Endpoint: endpoint, Username: "git-user", Secret: "private-git-test-canary"})
		require.NoError(t, err)
		return op.ID
	}
	owned := register(f.admin, "owned", "https://example.com")
	peer := register(f.owner, "peer", "https://example.com")
	wrong := register(f.admin, "wrong-origin", "https://other.example.com")
	update := UpdateProjectRepositoryCredential{TeamID: f.teamID, ProjectID: p.ID, ExpectedVersion: 1, CredentialID: &owned}
	_, err = f.service.UpdateProjectRepositoryCredential(ctx, f.owner, "developer", update)
	require.Error(t, err)
	for _, id := range []uuid.UUID{peer, wrong, uuid.New()} {
		bad := update
		bad.CredentialID = &id
		_, err = f.service.UpdateProjectRepositoryCredential(ctx, f.admin, uuid.NewString(), bad)
		require.ErrorIs(t, err, credential.ErrNotFound)
	}
	op, err := f.service.UpdateProjectRepositoryCredential(ctx, f.admin, "bind", update)
	require.NoError(t, err)
	replay, err := f.service.UpdateProjectRepositoryCredential(ctx, f.admin, "bind", update)
	require.NoError(t, err)
	require.Equal(t, op.ID, replay.ID)
	_, err = f.service.UpdateProjectRepositoryCredential(ctx, f.admin, "stale", update)
	require.ErrorIs(t, err, ErrConcurrentModification)
	input := CreateWorkspace{TeamID: f.teamID, ProjectID: p.ID, SourceBranch: "main", SourceCommit: strings.Repeat("a", 40), WorkBranch: "work/private", ImageReference: "registry.example.com/dev@sha256:" + strings.Repeat("b", 64)}
	_, err = f.service.CreateWorkspace(ctx, f.owner, "workspace", input)
	require.NoError(t, err)
	values, err := f.repo.ListWorkspaces(ctx, f.teamID, p.ID)
	require.NoError(t, err)
	require.Equal(t, &owned, values[0].RepositoryCredentialID)
	claim, err := f.repo.ClaimWorkspaceRuntime(ctx, time.Now().UTC(), time.Minute)
	require.NoError(t, err)
	source := persistence.NewWorkspaceGitCredentials(f.repo, vault)
	secret, err := source.Load(ctx, claim)
	require.NoError(t, err)
	require.Equal(t, "private-git-test-canary", string(secret.Secret))
	clear(secret.Secret)
	stale := claim
	stale.Token = uuid.New()
	_, err = source.Load(ctx, stale)
	require.ErrorIs(t, err, workspaceruntime.ErrLeaseLost)
	require.NoError(t, f.db.Table("team_memberships").Where("user_id = ? AND team_id = ?", f.admin.UserID.String(), f.teamID.String()).Update("status", "revoked").Error)
	_, err = source.Load(ctx, claim)
	require.EqualError(t, err, "WORKSPACE_GIT_CREDENTIAL_UNAVAILABLE")
	require.NoError(t, f.db.Table("team_memberships").Where("user_id = ? AND team_id = ?", f.admin.UserID.String(), f.teamID.String()).Update("status", "active").Error)
	update.ExpectedVersion = 2
	update.CredentialID = nil
	_, err = f.service.UpdateProjectRepositoryCredential(ctx, f.admin, "unbind", update)
	require.NoError(t, err)
	_, err = source.Load(ctx, claim)
	require.EqualError(t, err, "WORKSPACE_REPOSITORY_BINDING_CHANGED")
	update.ExpectedVersion = 3
	update.CredentialID = &owned
	_, err = f.service.UpdateProjectRepositoryCredential(ctx, f.admin, "rebind", update)
	require.NoError(t, err)
	_, err = f.service.RevokeCredential(ctx, f.admin, "revoke", RevokeCredential{TeamID: f.teamID, CredentialID: owned})
	require.NoError(t, err)
	_, err = source.Load(ctx, claim)
	require.EqualError(t, err, "WORKSPACE_GIT_CREDENTIAL_UNAVAILABLE")
	input.WorkBranch = "work/after-revoke"
	_, err = f.service.CreateWorkspace(ctx, f.owner, "after-revoke", input)
	require.ErrorIs(t, err, credential.ErrNotFound)
}

func TestTeamGitCredentialIsAdminManagedAndSurvivesCreatorDeparture(t *testing.T) {
	f, ctx := newEnvironmentFixture(t), context.Background()
	vault := credentialTestVault(t)
	f.service.WithCredentialVault(vault)
	input := RegisterCredential{TeamID: f.teamID, Name: "team-git", Kind: credential.GitHTTPS, Endpoint: "https://example.com", Username: "service", Secret: "team-test-secret", Ownership: "team"}
	_, err := f.service.RegisterCredential(ctx, f.owner, "developer-denied", input)
	require.Error(t, err)
	op, err := f.service.RegisterCredential(ctx, f.admin, "team-credential", input)
	require.NoError(t, err)
	otherAdmin := f.member(t, "admin2@example.com", f.teamID, team.RoleAdmin)
	_, err = f.service.CreateProject(ctx, f.owner, "team-project", CreateProject{TeamID: f.teamID, Slug: "team-project", RepositoryURL: "https://example.com/org/repo.git"})
	require.NoError(t, err)
	projects, err := f.repo.ListProjects(ctx, f.teamID)
	require.NoError(t, err)
	_, err = f.service.UpdateProjectRepositoryCredential(ctx, otherAdmin, "team-bind", UpdateProjectRepositoryCredential{TeamID: f.teamID, ProjectID: projects[0].ID, ExpectedVersion: 1, CredentialID: &op.ID})
	require.NoError(t, err)
	otherTeam := seedCommandTeam(t, f.db, "foreign-team")
	_, err = f.repo.FindUsableProjectGitCredential(ctx, otherTeam, op.ID, "https://example.com/org/repo.git", f.now)
	require.ErrorIs(t, err, credential.ErrNotFound)
	_, err = f.service.RevokeCredential(ctx, f.owner, "developer-revoke", RevokeCredential{TeamID: f.teamID, CredentialID: op.ID})
	require.ErrorIs(t, err, credential.ErrNotFound)
	require.NoError(t, f.db.Table("team_memberships").Where("user_id = ? AND team_id = ?", f.admin.UserID.String(), f.teamID.String()).Update("status", "revoked").Error)
	m, err := f.repo.FindUsableProjectGitCredential(ctx, f.teamID, op.ID, "https://example.com/org/repo.git", f.now)
	require.NoError(t, err)
	require.Equal(t, "team", m.Ownership)
	_, err = f.service.CreateWorkspace(ctx, f.owner, "team-workspace", CreateWorkspace{TeamID: f.teamID, ProjectID: projects[0].ID, SourceBranch: "main", SourceCommit: strings.Repeat("a", 40), WorkBranch: "work/team", ImageReference: "registry.example.com/dev@sha256:" + strings.Repeat("b", 64)})
	require.NoError(t, err)
	claim, err := f.repo.ClaimWorkspaceRuntime(ctx, time.Now().UTC(), time.Minute)
	require.NoError(t, err)
	gitCredential, err := persistence.NewWorkspaceGitCredentials(f.repo, vault).Load(ctx, claim)
	require.NoError(t, err)
	require.Equal(t, "team-test-secret", string(gitCredential.Secret))
	clear(gitCredential.Secret)
	_, err = f.service.RevokeCredential(ctx, otherAdmin, "team-revoke", RevokeCredential{TeamID: f.teamID, CredentialID: op.ID})
	require.NoError(t, err)
	_, err = persistence.NewWorkspaceGitCredentials(f.repo, vault).Load(ctx, claim)
	require.EqualError(t, err, "WORKSPACE_GIT_CREDENTIAL_UNAVAILABLE")
	_, err = f.repo.FindUsableProjectGitCredential(ctx, f.teamID, op.ID, "https://example.com/org/repo.git", f.now)
	require.ErrorIs(t, err, credential.ErrNotFound)
}
