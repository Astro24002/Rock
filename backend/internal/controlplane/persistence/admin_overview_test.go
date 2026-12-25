package persistence

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/delivery"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/team"
)

func TestPlatformOverviewCounts(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	repo := NewRepository(db)
	now := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	empty, err := repo.PlatformOverview(ctx, now)
	require.NoError(t, err)
	require.Equal(t, PlatformOverview{}, empty)

	seedUser(t, db, identity.UserStatusActive, "active@example.com")
	seedUser(t, db, identity.UserStatusDisabled, "disabled@example.com")
	platform := seedTeam(t, db, "platform-management-other", team.TeamStatusActive)
	require.NoError(t, db.Model(&platform).Update("platform_marker", true).Error)
	first := seedTeam(t, db, team.PlatformSlug, team.TeamStatusActive)
	second := seedTeam(t, db, "second", team.TeamStatusActive)
	seedTeam(t, db, "suspended", team.TeamStatusSuspended)

	require.NoError(t, db.Create(&projectRow{
		ID: uuid.NewString(), TeamID: first.ID, Slug: "repo", ProjectNumber: "260001",
		RepositoryHash: make([]byte, 32), Status: "active",
	}).Error)
	for _, id := range []string{first.ID, second.ID} {
		require.NoError(t, db.Create(&appRow{
			ID: uuid.New(), TeamID: uuid.MustParse(id), Slug: "service", Version: 3, Archived: id == second.ID,
		}).Error)
		for _, name := range []string{"test", "production"} {
			require.NoError(t, db.Create(&credential.DeliveryEnvironment{
				ID: uuid.NewString(), TeamID: id, Name: name, Protection: name,
			}).Error)
		}
	}
	require.NoError(t, db.Create(&developmentEnvironmentRow{
		ID: uuid.NewString(), Scope: "platform", CatalogKey: "platform", Slug: "dev-image",
	}).Error)

	got, err := repo.PlatformOverview(ctx, now)
	require.NoError(t, err)
	require.Equal(t, PlatformOverview{Users: 2, Teams: 3, Projects: 1, Applications: 2, Environments: 4}, got)
}

func TestPlatformOverviewTerminalActivityWindow(t *testing.T) {
	db := newTestDB(t)
	now := time.Date(2026, 12, 25, 9, 0, 0, 0, time.UTC)
	start := now.Add(-24 * time.Hour)
	for _, sample := range []struct {
		build, deployment string
		at                time.Time
	}{
		{"succeeded", "failed", start},
		{"succeeded", "failed", start.Add(time.Second)},
		{"failed", "succeeded", now.Add(-time.Minute)},
		{"running", "uncertain", now},
		{"canceled", "queued", now},
		{"succeeded", "failed", now},
		{"failed", "succeeded", now.Add(time.Second)},
	} {
		require.NoError(t, db.Create(&projectCIRunRow{ID: uuid.NewString(), Configuration: []byte("{}"), Result: []byte("{}"), Status: sample.build, CreatedAt: start, UpdatedAt: sample.at}).Error)
		require.NoError(t, db.Create(&delivery.Deployment{ID: uuid.New(), BindingID: uuid.New(), Status: sample.deployment, CreatedAt: start, UpdatedAt: sample.at}).Error)
	}
	got, err := NewRepository(db).PlatformOverview(t.Context(), now)
	require.NoError(t, err)
	require.Equal(t, PlatformOverview{BuildsSucceeded: 2, BuildsFailed: 1, DeploymentsSucceeded: 1, DeploymentsFailed: 2}, got)
}
