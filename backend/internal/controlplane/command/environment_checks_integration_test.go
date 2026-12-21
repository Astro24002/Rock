package command

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/environmentcheck"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/team"
)

func TestEnvironmentChecksAreAuthorizedIdempotentAndFixedToVersion(t *testing.T) {
	f, ctx := newEnvironmentFixture(t), context.Background()
	env := f.environment(t)
	_, err := f.service.CreateDevelopmentEnvironmentVersion(ctx, f.owner, "version", environmentVersionInput(f.teamID, env.ID, "v1", "a"))
	require.NoError(t, err)
	versions, err := f.repo.ListDevelopmentEnvironmentVersions(ctx, env.ID)
	require.NoError(t, err)
	v := versions[0]
	input := CheckEnvironmentVersion{TeamID: f.teamID, VersionID: v.ID}
	_, err = f.service.CheckEnvironmentVersion(ctx, f.peer, "peer-check", input)
	require.ErrorIs(t, err, ErrDevelopmentEnvironmentOwnerRequired)
	_, err = f.service.CheckEnvironmentVersion(ctx, f.owner, "foreign-check", CheckEnvironmentVersion{TeamID: uuid.New(), VersionID: v.ID})
	require.Error(t, err)
	op, err := f.service.CheckEnvironmentVersion(ctx, f.owner, "check", input)
	require.NoError(t, err)
	require.Equal(t, operation.StatusSucceeded, op.Status)
	replay, err := f.service.CheckEnvironmentVersion(ctx, f.owner, "check", input)
	require.NoError(t, err)
	require.Equal(t, op.ID, replay.ID)
	_, err = f.service.CheckEnvironmentVersion(ctx, f.owner, "check", CheckEnvironmentVersion{TeamID: f.teamID, VersionID: uuid.New()})
	require.ErrorIs(t, err, ErrIdempotencyConflict)
	failed, err := f.service.CheckEnvironmentVersion(ctx, f.admin, "another-check", input)
	require.ErrorIs(t, err, environmentcheck.ErrInProgress)
	require.Equal(t, operation.StatusFailed, failed.Status)
	values, err := f.repo.ListEnvironmentChecks(ctx, v.ID)
	require.NoError(t, err)
	require.Len(t, values, 1)
	require.Equal(t, v.ImageReference, values[0].ImageReference)
	require.Equal(t, op.ID, values[0].ID)
	// Execution rechecks membership instead of trusting authorization at command time.
	require.NoError(t, f.db.Table("team_memberships").Where("user_id = ?", f.owner.UserID.String()).Update("status", team.MembershipStatusRevoked).Error)
	claim, err := f.repo.ClaimEnvironmentCheck(ctx, time.Now().UTC(), time.Minute)
	require.NoError(t, err)
	_, err = f.repo.LoadEnvironmentCheck(ctx, claim)
	var denial *environmentcheck.Failure
	require.ErrorAs(t, err, &denial)
	require.Equal(t, "ENVIRONMENT_CHECK_NOT_AUTHORIZED", denial.Code)
	require.NoError(t, f.repo.FinishEnvironmentCheck(ctx, claim, environmentcheck.Result{}, denial.Code, time.Now().UTC()))
	_, err = f.service.CheckEnvironmentVersion(ctx, f.admin, "retry-check", input)
	require.NoError(t, err)
	values, err = f.repo.ListEnvironmentChecks(ctx, v.ID)
	require.NoError(t, err)
	require.Len(t, values, 2)
	fixed, err := f.repo.FindDevelopmentEnvironmentVersion(ctx, v.ID)
	require.NoError(t, err)
	require.Equal(t, v, fixed)
}
