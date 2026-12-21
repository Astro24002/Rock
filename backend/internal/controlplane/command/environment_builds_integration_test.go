package command

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/devenvironment"
	"rock/internal/controlplane/environmentbuild"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/team"
)

type buildProviderFunc func(context.Context, environmentbuild.Input, func(string) error) (string, error)

func (f buildProviderFunc) BuildEnvironment(ctx context.Context, in environmentbuild.Input, observe func(string) error) (string, error) {
	return f(ctx, in, observe)
}

func TestEnvironmentBuildPublishesImmutableVersionWithAuthorizationAndIdempotency(t *testing.T) {
	f, ctx := newEnvironmentFixture(t), context.Background()
	env := f.environment(t)
	_, err := f.service.CreateDevelopmentEnvironmentVersion(ctx, f.owner, "base", environmentVersionInput(f.teamID, env.ID, "base", "a"))
	require.NoError(t, err)
	versions, err := f.repo.ListDevelopmentEnvironmentVersions(ctx, env.ID)
	require.NoError(t, err)
	base := versions[0]
	input := BuildEnvironmentVersion{TeamID: f.teamID, EnvironmentID: env.ID, SourceVersionID: base.ID, Name: "custom", Script: "printf custom > /opt/marker"}
	_, err = f.service.BuildEnvironmentVersion(ctx, f.peer, "peer", input)
	require.ErrorIs(t, err, ErrDevelopmentEnvironmentOwnerRequired)
	op, err := f.service.BuildEnvironmentVersion(ctx, f.owner, "build", input)
	require.NoError(t, err)
	require.Equal(t, operation.StatusSucceeded, op.Status)
	replay, err := f.service.BuildEnvironmentVersion(ctx, f.owner, "build", input)
	require.NoError(t, err)
	require.Equal(t, op.ID, replay.ID)
	changed := input
	changed.Script = "different"
	_, err = f.service.BuildEnvironmentVersion(ctx, f.owner, "build", changed)
	require.ErrorIs(t, err, ErrIdempotencyConflict)
	_, err = f.service.BuildEnvironmentVersion(ctx, f.admin, "parallel", input)
	require.ErrorIs(t, err, environmentbuild.ErrInProgress)
	output := "localhost:15000/rock/output@sha256:" + strings.Repeat("b", 64)
	worker := environmentbuild.Worker{Store: f.repo, Provider: buildProviderFunc(func(ctx context.Context, in environmentbuild.Input, observe func(string) error) (string, error) {
		require.Equal(t, base, in.Source)
		require.Equal(t, input.Script, in.Build.Script)
		require.NoError(t, observe("publishing"))
		return output, nil
	})}
	require.NoError(t, worker.RunOnce(ctx))
	require.ErrorIs(t, worker.RunOnce(ctx), environmentbuild.ErrNoWork)
	values, err := f.repo.ListEnvironmentBuilds(ctx, env.ID)
	require.NoError(t, err)
	require.Len(t, values, 1)
	require.Equal(t, "succeeded", values[0].Status)
	v, err := f.repo.FindDevelopmentEnvironmentVersion(ctx, values[0].VersionID)
	require.NoError(t, err)
	require.Equal(t, output, v.ImageReference)
	require.Equal(t, base.StartupCommand, v.StartupCommand)
	require.Equal(t, base.RunUser, v.RunUser)
	fixed, err := f.repo.FindDevelopmentEnvironmentVersion(ctx, base.ID)
	require.NoError(t, err)
	require.Equal(t, base, fixed)
	_, err = f.service.BuildEnvironmentVersion(ctx, f.owner, "duplicate-version", input)
	require.Error(t, err)
}

func TestEnvironmentBuildLeaseAndFailedOrRevokedExecutionCannotCreateVersion(t *testing.T) {
	for _, scenario := range []string{"script-failed", "revoked-before-run", "revoked-before-publish", "team-disabled", "version-race"} {
		t.Run(scenario, func(t *testing.T) {
			f, ctx := newEnvironmentFixture(t), context.Background()
			env := f.environment(t)
			_, err := f.service.CreateDevelopmentEnvironmentVersion(ctx, f.owner, "base", environmentVersionInput(f.teamID, env.ID, "base", "a"))
			require.NoError(t, err)
			versions, err := f.repo.ListDevelopmentEnvironmentVersions(ctx, env.ID)
			require.NoError(t, err)
			input := BuildEnvironmentVersion{TeamID: f.teamID, EnvironmentID: env.ID, SourceVersionID: versions[0].ID, Name: "next", Script: "true"}
			_, err = f.service.BuildEnvironmentVersion(ctx, f.owner, "build", input)
			require.NoError(t, err)
			now := time.Now().UTC()
			first, err := f.repo.ClaimEnvironmentBuild(ctx, now, time.Second)
			require.NoError(t, err)
			second, err := f.repo.ClaimEnvironmentBuild(ctx, now.Add(2*time.Second), time.Minute)
			require.NoError(t, err)
			require.NotEqual(t, first.Token, second.Token)
			require.ErrorIs(t, f.repo.FinishEnvironmentBuild(ctx, first, "", "OLD", now.Add(2*time.Second)), environmentbuild.ErrLeaseLost)
			if scenario == "revoked-before-run" || scenario == "revoked-before-publish" {
				require.NoError(t, f.db.Table("team_memberships").Where("user_id = ?", f.owner.UserID.String()).Update("status", team.MembershipStatusRevoked).Error)
			}
			if scenario == "team-disabled" {
				require.NoError(t, f.db.Table("teams").Where("id = ?", f.teamID.String()).Update("status", team.TeamStatusDisabled).Error)
			}
			if scenario == "revoked-before-run" {
				_, err = f.repo.LoadEnvironmentBuild(ctx, second)
				var denied *environmentbuild.Failure
				require.ErrorAs(t, err, &denied)
			}
			if scenario == "version-race" {
				_, err = f.service.CreateDevelopmentEnvironmentVersion(ctx, f.admin, "registered-meanwhile", environmentVersionInput(f.teamID, env.ID, "next", "c"))
				require.NoError(t, err)
			}
			code := ""
			if scenario == "script-failed" {
				code = "ENVIRONMENT_BUILD_SCRIPT_FAILED"
			}
			require.NoError(t, f.repo.FinishEnvironmentBuild(ctx, second, "localhost:15000/rock/output@sha256:"+strings.Repeat("b", 64), code, now.Add(2*time.Second)))
			values, err := f.repo.ListEnvironmentBuilds(ctx, env.ID)
			require.NoError(t, err)
			require.Equal(t, "failed", values[0].Status)
			require.Empty(t, values[0].ImageReference)
			_, err = f.repo.FindDevelopmentEnvironmentVersion(ctx, values[0].VersionID)
			require.Error(t, err)
		})
	}
}

func TestBuildInputRejectsMissingOrOversizedRecipe(t *testing.T) {
	input := BuildEnvironmentVersion{EnvironmentID: uuid.New(), SourceVersionID: uuid.New(), Name: "v1", Script: "\x00"}
	require.Error(t, input.Normalize())
	input.Script = strings.Repeat("a", 16385)
	require.Error(t, input.Normalize())
}

func TestEnvironmentBuildCannotUseAnotherTeamsBaseVersion(t *testing.T) {
	f, ctx := newEnvironmentFixture(t), context.Background()
	env := f.environment(t)
	otherTeam := seedCommandTeam(t, f.db, "foreign-build")
	foreign := devenvironment.Environment{ID: uuid.New(), TeamID: &otherTeam, OwnerUserID: &f.owner.UserID, Scope: devenvironment.ScopeUser, Slug: "foreign", Name: "Foreign", CreatedAt: f.now}
	require.NoError(t, f.repo.CreateDevelopmentEnvironment(ctx, foreign))
	config := devenvironment.Configuration{ImageReference: "example.com/ide@sha256:" + strings.Repeat("a", 64)}
	require.NoError(t, config.Normalize())
	base := devenvironment.Version{ID: uuid.New(), EnvironmentID: foreign.ID, Name: "v1", Configuration: config, CreatedByUserID: f.owner.UserID, CreatedAt: f.now}
	require.NoError(t, f.repo.CreateDevelopmentEnvironmentVersion(ctx, base))
	_, err := f.service.BuildEnvironmentVersion(ctx, f.owner, "foreign-base", BuildEnvironmentVersion{TeamID: f.teamID, EnvironmentID: env.ID, SourceVersionID: base.ID, Name: "v1", Script: "true"})
	require.ErrorIs(t, err, ErrDevelopmentEnvironmentVersionNotFound)
	values, err := f.repo.ListEnvironmentBuilds(ctx, env.ID)
	require.NoError(t, err)
	require.Empty(t, values)
}

type deniedBuildProvider struct{ built, cleaned bool }

func (p *deniedBuildProvider) BuildEnvironment(context.Context, environmentbuild.Input, func(string) error) (string, error) {
	p.built = true
	return "", nil
}
func (p *deniedBuildProvider) CleanupBuild(context.Context, environmentbuild.Input) error {
	p.cleaned = true
	return nil
}
func TestEnvironmentBuildWorkerCleansInterruptedAttemptAfterUserDisabled(t *testing.T) {
	f, ctx := newEnvironmentFixture(t), context.Background()
	env := f.environment(t)
	_, err := f.service.CreateDevelopmentEnvironmentVersion(ctx, f.owner, "base", environmentVersionInput(f.teamID, env.ID, "v1", "a"))
	require.NoError(t, err)
	versions, err := f.repo.ListDevelopmentEnvironmentVersions(ctx, env.ID)
	require.NoError(t, err)
	_, err = f.service.BuildEnvironmentVersion(ctx, f.owner, "build", BuildEnvironmentVersion{TeamID: f.teamID, EnvironmentID: env.ID, SourceVersionID: versions[0].ID, Name: "v2", Script: "true"})
	require.NoError(t, err)
	require.NoError(t, f.db.Table("users").Where("id = ?", f.owner.UserID.String()).Update("status", "disabled").Error)
	provider := &deniedBuildProvider{}
	require.NoError(t, (environmentbuild.Worker{Store: f.repo, Provider: provider}).RunOnce(ctx))
	require.False(t, provider.built)
	require.True(t, provider.cleaned)
	values, err := f.repo.ListEnvironmentBuilds(ctx, env.ID)
	require.NoError(t, err)
	require.Equal(t, "ENVIRONMENT_BUILD_NOT_AUTHORIZED", values[0].ErrorCode)
}
