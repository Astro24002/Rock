package persistence

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/devenvironment"
	"rock/internal/controlplane/environmentcheck"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/outbox"
)

func environmentCheckFixture(t *testing.T) (*Repository, environmentcheck.Check, time.Time) {
	t.Helper()
	repo, w, now := runtimeFixture(t)
	ctx := context.Background()
	env := devenvironment.Environment{ID: uuid.New(), Scope: devenvironment.ScopeUser, TeamID: &w.TeamID, OwnerUserID: &w.OwnerUserID, Slug: "check-test", Name: "Check", CreatedAt: now}
	require.NoError(t, repo.CreateDevelopmentEnvironment(ctx, env))
	cfg := devenvironment.Configuration{ImageReference: "example.com/ide@sha256:" + strings.Repeat("a", 64)}
	require.NoError(t, cfg.Normalize())
	version := devenvironment.Version{ID: uuid.New(), EnvironmentID: env.ID, Name: "v1", Configuration: cfg, CreatedByUserID: w.OwnerUserID, CreatedAt: now}
	require.NoError(t, repo.CreateDevelopmentEnvironmentVersion(ctx, version))
	op := testOperation(w.OwnerUserID.String(), "check-test", now)
	op.Type = operation.TypeEnvironmentVersionCheck
	require.NoError(t, repo.CreateOperation(ctx, op))
	value := environmentcheck.Check{ID: op.ID, VersionID: version.ID, RequestedByUserID: w.OwnerUserID, ImageReference: version.ImageReference, Status: "pending", Phase: "queued", CreatedAt: now, UpdatedAt: now}
	require.NoError(t, repo.CreateEnvironmentCheck(ctx, value))
	event := testOutbox(op.ID, now)
	event.EventType = outbox.EventEnvironmentCheckRequested
	event.AggregateType = outbox.AggregateTypeEnvironmentCheck
	event.AggregateID = value.ID
	require.NoError(t, repo.CreateOutbox(ctx, event))
	return repo, value, now
}

func TestEnvironmentCheckLeaseFencesOldWorkerAndPreservesHistory(t *testing.T) {
	repo, value, now := environmentCheckFixture(t)
	ctx := context.Background()
	first, err := repo.ClaimEnvironmentCheck(ctx, now, time.Minute)
	require.NoError(t, err)
	_, err = repo.ClaimEnvironmentCheck(ctx, now, time.Minute)
	require.ErrorIs(t, err, environmentcheck.ErrNoWork)
	later := now.Add(2 * time.Minute)
	second, err := repo.ClaimEnvironmentCheck(ctx, later, time.Minute)
	require.NoError(t, err)
	require.NotEqual(t, first.Token, second.Token)
	require.ErrorIs(t, repo.ObserveEnvironmentCheck(ctx, first, "old", environmentcheck.Result{}, later), environmentcheck.ErrLeaseLost)
	require.ErrorIs(t, repo.RenewEnvironmentCheck(ctx, first, later, time.Minute), environmentcheck.ErrLeaseLost)
	require.ErrorIs(t, repo.FinishEnvironmentCheck(ctx, first, environmentcheck.Result{}, "OLD", later), environmentcheck.ErrLeaseLost)
	require.NoError(t, repo.FinishEnvironmentCheck(ctx, second, environmentcheck.Result{CleanupReady: true}, "ENVIRONMENT_TOOLS_INVALID", later))
	values, err := repo.ListEnvironmentChecks(ctx, value.VersionID)
	require.NoError(t, err)
	require.Len(t, values, 1)
	require.Equal(t, "failed", values[0].Status)
	require.Equal(t, "ENVIRONMENT_TOOLS_INVALID", values[0].ErrorCode)
	newer := value
	newer.ID = uuid.New()
	require.Error(t, repo.CreateEnvironmentCheck(ctx, newer), "unknown operation cannot create a check")
}

type environmentCheckProviderFunc func(context.Context, environmentcheck.Input, func(string, environmentcheck.Result) error) (environmentcheck.Result, error)

func (f environmentCheckProviderFunc) CheckEnvironment(ctx context.Context, in environmentcheck.Input, observe func(string, environmentcheck.Result) error) (environmentcheck.Result, error) {
	return f(ctx, in, observe)
}

type deniedEnvironmentProvider struct{ checked, cleaned bool }

func (p *deniedEnvironmentProvider) CheckEnvironment(context.Context, environmentcheck.Input, func(string, environmentcheck.Result) error) (environmentcheck.Result, error) {
	p.checked = true
	return environmentcheck.Result{}, nil
}
func (p *deniedEnvironmentProvider) CleanupEnvironment(context.Context, environmentcheck.Input) error {
	p.cleaned = true
	return nil
}

func TestEnvironmentWorkerCleansPreviousAttemptAfterRequesterIsDisabled(t *testing.T) {
	repo, value, _ := environmentCheckFixture(t)
	ctx := context.Background()
	require.NoError(t, repo.db.Table("users").Where("id = ?", value.RequestedByUserID.String()).Update("status", "disabled").Error)
	provider := &deniedEnvironmentProvider{}
	require.NoError(t, (environmentcheck.Worker{Store: repo, Provider: provider}).RunOnce(ctx))
	require.False(t, provider.checked)
	require.True(t, provider.cleaned)
	values, err := repo.ListEnvironmentChecks(ctx, value.VersionID)
	require.NoError(t, err)
	require.Equal(t, "failed", values[0].Status)
	require.Equal(t, "ENVIRONMENT_CHECK_NOT_AUTHORIZED", values[0].ErrorCode)
	require.True(t, values[0].Result.CleanupReady)
}

func TestEnvironmentWorkerRequiresCleanupBeforePassingAndRecordsBusinessFailure(t *testing.T) {
	for _, kind := range []string{"passed", "cleanup", "tool"} {
		t.Run(kind, func(t *testing.T) {
			repo, value, _ := environmentCheckFixture(t)
			ctx := context.Background()
			provider := environmentCheckProviderFunc(func(ctx context.Context, in environmentcheck.Input, observe func(string, environmentcheck.Result) error) (environmentcheck.Result, error) {
				require.Equal(t, value.ID, in.Check.ID)
				require.Equal(t, value.ImageReference, in.Version.ImageReference)
				require.NotEqual(t, uuid.Nil, in.AttemptID)
				result := environmentcheck.Result{ImageReady: true, ToolsReady: true, IDEReady: true, SSHReady: true, SSHUserReady: true, AIToolsReady: true, CleanupReady: kind != "cleanup"}
				require.NoError(t, observe("checking_contract", result))
				if kind == "tool" {
					result.AIToolsReady = false
					return result, environmentcheck.Fail("ENVIRONMENT_AI_TOOL_MISSING")
				}
				return result, nil
			})
			require.NoError(t, (environmentcheck.Worker{Store: repo, Provider: provider}).RunOnce(ctx))
			values, err := repo.ListEnvironmentChecks(ctx, value.VersionID)
			require.NoError(t, err)
			require.Len(t, values, 1)
			if kind == "passed" {
				require.Equal(t, "passed", values[0].Status)
			} else {
				require.Equal(t, "failed", values[0].Status)
			}
			if kind == "cleanup" {
				require.Equal(t, "ENVIRONMENT_CHECK_INCOMPLETE", values[0].ErrorCode)
			}
			require.ErrorIs(t, (environmentcheck.Worker{Store: repo, Provider: provider}).RunOnce(ctx), environmentcheck.ErrNoWork)
		})
	}
}
