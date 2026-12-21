package command

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/devenvironment"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/workspaceruntime"
)

func TestRegistryBindingRequiresExplicitOwnerGrantAndMatchingTeamOrigin(t *testing.T) {
	f, ctx := newEnvironmentFixture(t), context.Background()
	f.service.WithCredentialVault(credentialTestVault(t))
	env := f.environment(t)
	register := func(actor Actor, kind credential.Kind, endpoint string) uuid.UUID {
		op, err := f.service.RegisterCredential(ctx, actor, uuid.NewString(), RegisterCredential{TeamID: f.teamID, Name: uuid.NewString(), Kind: kind, Endpoint: endpoint, Username: "pull-user", Secret: "registry-canary"})
		require.NoError(t, err)
		return op.ID
	}
	owned := register(f.owner, credential.Registry, "https://registry.example.com")
	for _, id := range []uuid.UUID{register(f.peer, credential.Registry, "https://registry.example.com"), register(f.owner, credential.Registry, "https://other.test"), register(f.owner, credential.GitHTTPS, "https://registry.example.com"), uuid.New()} {
		input := environmentVersionInput(f.teamID, env.ID, uuid.NewString(), "a")
		input.RegistryCredentialID = &id
		_, err := f.service.CreateDevelopmentEnvironmentVersion(ctx, f.owner, uuid.NewString(), input)
		require.ErrorIs(t, err, credential.ErrNotFound)
	}
	input := environmentVersionInput(f.teamID, env.ID, "private", "a")
	input.RegistryCredentialID = &owned
	_, err := f.service.CreateDevelopmentEnvironmentVersion(ctx, f.admin, "cannot-grant-other-owner", input)
	require.ErrorIs(t, err, credential.ErrNotFound)
	op, err := f.service.CreateDevelopmentEnvironmentVersion(ctx, f.owner, "grant", input)
	require.NoError(t, err)
	replay, err := f.service.CreateDevelopmentEnvironmentVersion(ctx, f.owner, "grant", input)
	require.NoError(t, err)
	require.Equal(t, op.ID, replay.ID)
	input.RegistryCredentialID = nil
	_, err = f.service.CreateDevelopmentEnvironmentVersion(ctx, f.owner, "grant", input)
	require.ErrorIs(t, err, ErrIdempotencyConflict)
	versions, err := f.repo.ListDevelopmentEnvironmentVersions(ctx, env.ID)
	require.NoError(t, err)
	require.Equal(t, &owned, versions[0].RegistryCredentialID)
	_, err = resolveEnvironmentVersion(ctx, f.repo, uuid.New(), versions[0].ID, f.now)
	require.ErrorIs(t, err, ErrDevelopmentEnvironmentVersionNotFound)
	_, err = f.service.RevokeCredential(ctx, f.owner, "revoke", RevokeCredential{TeamID: f.teamID, CredentialID: owned})
	require.NoError(t, err)
	_, err = f.service.CheckEnvironmentVersion(ctx, f.owner, "after-revoke-check", CheckEnvironmentVersion{TeamID: f.teamID, VersionID: versions[0].ID})
	require.ErrorIs(t, err, credential.ErrNotFound)
	_, err = resolveEnvironmentVersion(ctx, f.repo, f.teamID, versions[0].ID, f.now)
	require.ErrorIs(t, err, credential.ErrNotFound)
}

func TestRuntimeRegistrySecretsRequireLiveLeaseAndCurrentCredentialEligibility(t *testing.T) {
	f, ctx := newEnvironmentFixture(t), context.Background()
	vault := credentialTestVault(t)
	f.service.WithCredentialVault(vault)
	env := f.environment(t)
	op, err := f.service.RegisterCredential(ctx, f.owner, "register", RegisterCredential{TeamID: f.teamID, Name: "registry", Kind: credential.Registry, Endpoint: "https://registry.example.com", Username: "pull-user", Secret: "registry-runtime-canary"})
	require.NoError(t, err)
	input := environmentVersionInput(f.teamID, env.ID, "private", "a")
	input.RegistryCredentialID = &op.ID
	_, err = f.service.CreateDevelopmentEnvironmentVersion(ctx, f.owner, "version", input)
	require.NoError(t, err)
	versions, err := f.repo.ListDevelopmentEnvironmentVersions(ctx, env.ID)
	require.NoError(t, err)
	v := versions[0]
	_, err = f.service.CheckEnvironmentVersion(ctx, f.owner, "check", CheckEnvironmentVersion{TeamID: f.teamID, VersionID: v.ID})
	require.NoError(t, err)
	_, err = f.service.BuildEnvironmentVersion(ctx, f.owner, "build", BuildEnvironmentVersion{TeamID: f.teamID, EnvironmentID: env.ID, SourceVersionID: v.ID, Name: "derived", Script: "true"})
	require.NoError(t, err)
	_, err = f.service.CreateProject(ctx, f.peer, "project", CreateProject{TeamID: f.teamID, Slug: "registry", RepositoryURL: "https://example.com/rock/registry.git"})
	require.NoError(t, err)
	projects, err := f.repo.ListProjects(ctx, f.teamID)
	require.NoError(t, err)
	_, err = f.service.CreateWorkspace(ctx, f.peer, "workspace", CreateWorkspace{TeamID: f.teamID, ProjectID: projects[0].ID, SourceBranch: "main", SourceCommit: strings.Repeat("a", 40), WorkBranch: "work/private", EnvironmentVersionID: &v.ID})
	require.NoError(t, err)
	now := time.Now().UTC()
	wc, err := f.repo.ClaimWorkspaceRuntime(ctx, now, time.Minute)
	require.NoError(t, err)
	cc, err := f.repo.ClaimEnvironmentCheck(ctx, now, time.Minute)
	require.NoError(t, err)
	bc, err := f.repo.ClaimEnvironmentBuild(ctx, now, time.Minute)
	require.NoError(t, err)
	source := persistence.NewRuntimeRegistryCredentials(f.repo, vault)
	loads := []func() (workspaceruntime.RegistryCredential, error){func() (workspaceruntime.RegistryCredential, error) { return source.LoadWorkspace(ctx, wc) }, func() (workspaceruntime.RegistryCredential, error) { return source.LoadCheck(ctx, cc) }, func() (workspaceruntime.RegistryCredential, error) { return source.LoadBuild(ctx, bc) }}
	for _, load := range loads {
		value, err := load()
		require.NoError(t, err)
		require.Equal(t, "registry-runtime-canary", string(value.Secret))
		clear(value.Secret)
	}
	staleW, staleC, staleB := wc, cc, bc
	staleW.Token, staleC.Token, staleB.Token = uuid.New(), uuid.New(), uuid.New()
	_, err = source.LoadWorkspace(ctx, staleW)
	require.EqualError(t, err, "REGISTRY_CREDENTIAL_UNAVAILABLE")
	_, err = source.LoadCheck(ctx, staleC)
	require.EqualError(t, err, "REGISTRY_CREDENTIAL_UNAVAILABLE")
	_, err = source.LoadBuild(ctx, staleB)
	require.EqualError(t, err, "REGISTRY_CREDENTIAL_UNAVAILABLE")
	_, err = persistence.NewRuntimeRegistryCredentials(f.repo, nil).LoadWorkspace(ctx, wc)
	require.EqualError(t, err, "REGISTRY_CREDENTIAL_UNAVAILABLE")
	for _, status := range []string{"revoked", "active"} {
		require.NoError(t, f.db.Table("team_memberships").Where("team_id = ? AND user_id = ?", f.teamID.String(), f.owner.UserID.String()).Update("status", status).Error)
		for _, load := range loads {
			value, err := load()
			if status == "revoked" {
				require.EqualError(t, err, "REGISTRY_CREDENTIAL_UNAVAILABLE")
			} else {
				require.NoError(t, err)
				clear(value.Secret)
			}
		}
	}
	// Published output belongs to the operator registry and cannot inherit source authentication.
	require.NoError(t, f.repo.FinishEnvironmentBuild(ctx, bc, "output.example.com/derived@sha256:"+strings.Repeat("b", 64), "", now))
	versions, err = f.repo.ListDevelopmentEnvironmentVersions(ctx, env.ID)
	require.NoError(t, err)
	for _, v := range versions {
		if v.Name == "derived" {
			require.Nil(t, v.RegistryCredentialID)
		}
	}
	_, err = f.service.RevokeCredential(ctx, f.owner, "revoke", RevokeCredential{TeamID: f.teamID, CredentialID: op.ID})
	require.NoError(t, err)
	for _, load := range loads[:2] {
		_, err = load()
		require.EqualError(t, err, "REGISTRY_CREDENTIAL_UNAVAILABLE")
	}
}

func TestPlatformVersionsCannotBindTeamRegistryCredentials(t *testing.T) {
	f, ctx := newEnvironmentFixture(t), context.Background()
	f.service.WithCredentialVault(credentialTestVault(t))
	op, err := f.service.RegisterCredential(ctx, f.owner, "register", RegisterCredential{TeamID: f.teamID, Name: "registry", Kind: credential.Registry, Endpoint: "https://registry.example.com", Username: "user", Secret: "canary"})
	require.NoError(t, err)
	cfg := devenvironment.Configuration{ImageReference: "registry.example.com/ide@sha256:" + strings.Repeat("a", 64), RegistryCredentialID: &op.ID}
	require.NoError(t, cfg.Normalize())
	require.ErrorIs(t, requireRegistryCredential(ctx, f.repo, uuid.Nil, cfg, nil, f.now), credential.ErrNotFound)
}
