package main

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"rock/internal/controlplane/account"
	"rock/internal/controlplane/bootstrap"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/testkit"
)

func TestConfigureAdministratorPreservesResourcesAndRevokesSessions(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+uuid.NewString()+"?mode=memory&cache=shared&_foreign_keys=on"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { sqlDB.Close() })
	require.NoError(t, persistence.AutoMigrateForTest(db))
	now, ctx := time.Now().UTC(), context.Background()
	repo := persistence.NewRepository(db)
	manifest := bootstrap.Manifest{PlatformAdmin: true, GrantReference: "account-configuration-test"}
	manifest.User.ID, manifest.Team.ID = uuid.New(), uuid.New()
	manifest.User.Email, manifest.User.DisplayName = "old@example.com", "Administrator"
	manifest.Team.Slug, manifest.Team.Name = "existing-team", "Existing team"
	_, err = bootstrap.NewService(repo, testkit.FixedClock{Time: now}).Apply(ctx, manifest)
	require.NoError(t, err)
	hash, err := account.HashPassword("old-password")
	require.NoError(t, err)
	require.NoError(t, repo.EnsureLoginAccount(ctx, manifest.User.ID, hash, now))
	accounts := account.Service{Store: repo, Clock: testkit.FixedClock{Time: now}}
	_, oldSession, err := accounts.Login(ctx, manifest.User.Email, "old-password")
	require.NoError(t, err)
	manifest.User.Email = "new-admin@example.com"
	hash, err = account.HashPassword("123456")
	require.NoError(t, err)
	require.NoError(t, configureAdminAccount(ctx, db, manifest, hash, now))
	_, err = accounts.Resolve(ctx, oldSession)
	require.ErrorIs(t, err, account.ErrInvalidSession)
	_, _, err = accounts.Login(ctx, manifest.User.Email, "123456")
	require.NoError(t, err)
	memberships, err := repo.ListEffectiveMemberships(ctx, manifest.User.ID, now)
	require.NoError(t, err)
	require.Len(t, memberships, 1)
	_, err = repo.FindEffectivePlatformAdmin(ctx, manifest.User.ID, now)
	require.NoError(t, err)
}
