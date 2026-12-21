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
)

func TestPrivatePublicationRequiresOwnerGrantAndSnapshotsTarget(t *testing.T) {
	f, ctx := newEnvironmentFixture(t), context.Background()
	vault := credentialTestVault(t)
	f.service.WithCredentialVault(vault).WithEnvironmentRegistryPrefix("output.example.com/rock")
	env := f.environment(t)
	_, err := f.service.CreateDevelopmentEnvironmentVersion(ctx, f.owner, "base", environmentVersionInput(f.teamID, env.ID, "base", "a"))
	require.NoError(t, err)
	versions, err := f.repo.ListDevelopmentEnvironmentVersions(ctx, env.ID)
	require.NoError(t, err)
	register := func(actor Actor, kind credential.Kind, endpoint string) uuid.UUID {
		op, err := f.service.RegisterCredential(ctx, actor, uuid.NewString(), RegisterCredential{TeamID: f.teamID, Name: uuid.NewString(), Kind: kind, Endpoint: endpoint, Username: "publisher", Secret: "publish-canary"})
		require.NoError(t, err)
		return op.ID
	}
	owned := register(f.owner, credential.Registry, "https://output.example.com")
	input := BuildEnvironmentVersion{TeamID: f.teamID, EnvironmentID: env.ID, SourceVersionID: versions[0].ID, Name: "derived", Script: "true", PublishCredentialID: &owned}
	for _, id := range []uuid.UUID{register(f.peer, credential.Registry, "https://output.example.com"), register(f.owner, credential.Registry, "https://other.test"), register(f.owner, credential.GitHTTPS, "https://output.example.com"), uuid.New()} {
		invalid := input
		invalid.PublishCredentialID = &id
		_, err := f.service.BuildEnvironmentVersion(ctx, f.owner, uuid.NewString(), invalid)
		require.ErrorIs(t, err, credential.ErrNotFound)
	}
	_, err = f.service.BuildEnvironmentVersion(ctx, f.admin, "cannot-grant-others", input)
	require.ErrorIs(t, err, credential.ErrNotFound)
	f.service.WithEnvironmentRegistryPrefix("")
	_, err = f.service.BuildEnvironmentVersion(ctx, f.owner, "missing-target", input)
	require.ErrorIs(t, err, ErrInvalidCommand)
	f.service.WithEnvironmentRegistryPrefix("output.example.com/rock")
	op, err := f.service.BuildEnvironmentVersion(ctx, f.owner, "publish", input)
	require.NoError(t, err)
	f.service.WithEnvironmentRegistryPrefix("other.example.com/changed")
	replay, err := f.service.BuildEnvironmentVersion(ctx, f.owner, "publish", input)
	require.NoError(t, err)
	require.Equal(t, op.ID, replay.ID)
	changed := input
	changed.PublishCredentialID = nil
	_, err = f.service.BuildEnvironmentVersion(ctx, f.owner, "publish", changed)
	require.ErrorIs(t, err, ErrIdempotencyConflict)

	now := time.Now().UTC()
	c, err := f.repo.ClaimEnvironmentBuild(ctx, now, time.Minute)
	require.NoError(t, err)
	source := persistence.NewRuntimeRegistryCredentials(f.repo, vault)
	stale := c
	stale.Token = uuid.New()
	_, err = source.LoadPublish(ctx, stale)
	require.EqualError(t, err, "REGISTRY_CREDENTIAL_UNAVAILABLE")
	_, err = persistence.NewRuntimeRegistryCredentials(f.repo, nil).LoadPublish(ctx, c)
	require.EqualError(t, err, "REGISTRY_CREDENTIAL_UNAVAILABLE")
	secret, err := source.LoadPublish(ctx, c)
	require.NoError(t, err)
	require.Equal(t, "publish-canary", string(secret.Secret))
	clear(secret.Secret)
	in, err := f.repo.LoadEnvironmentBuild(ctx, c)
	require.NoError(t, err)
	require.Equal(t, "output.example.com/rock", in.Build.RegistryPrefix)
	require.Equal(t, &owned, in.Build.PublishCredentialID)
	output := "output.example.com/rock/derived@sha256:" + strings.Repeat("b", 64)
	require.NoError(t, f.repo.FinishEnvironmentBuild(ctx, c, output, "", now))
	v, err := f.repo.FindDevelopmentEnvironmentVersion(ctx, in.Build.VersionID)
	require.NoError(t, err)
	require.Equal(t, &owned, v.RegistryCredentialID)
	_, err = resolveEnvironmentVersion(ctx, f.repo, f.teamID, v.ID, f.now)
	require.NoError(t, err)
	_, err = f.service.CheckEnvironmentVersion(ctx, f.owner, "check-published-result", CheckEnvironmentVersion{TeamID: f.teamID, VersionID: v.ID})
	require.NoError(t, err)
	_, err = source.LoadPublish(ctx, c)
	require.EqualError(t, err, "REGISTRY_CREDENTIAL_UNAVAILABLE")
}

func TestPrivatePublicationRechecksAuthorizationAndRejectsDifferentOutput(t *testing.T) {
	for _, scenario := range []string{"revoked", "owner-disabled", "owner-membership-revoked", "wrong-output"} {
		t.Run(scenario, func(t *testing.T) {
			f, ctx := newEnvironmentFixture(t), context.Background()
			vault := credentialTestVault(t)
			f.service.WithCredentialVault(vault).WithEnvironmentRegistryPrefix("output.example.com/rock")
			env := f.environment(t)
			_, err := f.service.CreateDevelopmentEnvironmentVersion(ctx, f.owner, "base", environmentVersionInput(f.teamID, env.ID, "base", "a"))
			require.NoError(t, err)
			versions, err := f.repo.ListDevelopmentEnvironmentVersions(ctx, env.ID)
			require.NoError(t, err)
			op, err := f.service.RegisterCredential(ctx, f.owner, "credential", RegisterCredential{TeamID: f.teamID, Name: "publisher", Kind: credential.Registry, Endpoint: "https://output.example.com", Username: "publisher", Secret: "publish-canary"})
			require.NoError(t, err)
			_, err = f.service.BuildEnvironmentVersion(ctx, f.owner, "build", BuildEnvironmentVersion{TeamID: f.teamID, EnvironmentID: env.ID, SourceVersionID: versions[0].ID, Name: "derived", Script: "true", PublishCredentialID: &op.ID})
			require.NoError(t, err)
			now := time.Now().UTC()
			c, err := f.repo.ClaimEnvironmentBuild(ctx, now, time.Minute)
			require.NoError(t, err)
			in, err := f.repo.LoadEnvironmentBuild(ctx, c)
			require.NoError(t, err)
			output := "output.example.com/rock/derived@sha256:" + strings.Repeat("b", 64)
			switch scenario {
			case "revoked":
				_, err = f.service.RevokeCredential(ctx, f.owner, "revoke", RevokeCredential{TeamID: f.teamID, CredentialID: op.ID})
			case "owner-disabled":
				err = f.db.Table("users").Where("id = ?", f.owner.UserID.String()).Update("status", "disabled").Error
			case "owner-membership-revoked":
				err = f.db.Table("team_memberships").Where("user_id = ?", f.owner.UserID.String()).Update("status", "revoked").Error
			case "wrong-output":
				output = "other.example.com/derived@sha256:" + strings.Repeat("b", 64)
			}
			require.NoError(t, err)
			if scenario != "wrong-output" {
				_, err = persistence.NewRuntimeRegistryCredentials(f.repo, vault).LoadPublish(ctx, c)
				require.EqualError(t, err, "REGISTRY_CREDENTIAL_UNAVAILABLE")
			}
			require.NoError(t, f.repo.FinishEnvironmentBuild(ctx, c, output, "", now))
			builds, err := f.repo.ListEnvironmentBuilds(ctx, env.ID)
			require.NoError(t, err)
			require.Equal(t, "failed", builds[0].Status)
			_, err = f.repo.FindDevelopmentEnvironmentVersion(ctx, in.Build.VersionID)
			require.Error(t, err)
		})
	}
}
