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

func TestWaitDatabaseDoesNotBootstrap(t *testing.T) {
	t.Setenv("ROCK_CONTROL_PLANE_DATABASE_DSN", "postgres://localhost/rock")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.EqualError(t, run(ctx, []string{"-wait-database"}), "database not ready")
	require.ErrorContains(t, run(ctx, []string{"-wait-database", "-skip-initialized"}), "cannot be combined")
	require.ErrorContains(t, run(ctx, []string{"-default-admin", "-password-file", "/tmp/password"}), "cannot be combined")
}

func TestBuiltinAdministrator(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+uuid.NewString()+"?mode=memory&cache=shared&_foreign_keys=on"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { sqlDB.Close() })
	require.NoError(t, persistence.AutoMigrateForTest(db))
	ctx := context.Background()
	require.NoError(t, initialize(ctx, db, "", "", true))
	repo := persistence.NewRepository(db)
	for _, table := range []string{"teams", "team_memberships"} {
		var rows int64
		require.NoError(t, db.Table(table).Count(&rows).Error)
		require.Zero(t, rows)
	}
	accounts := account.Service{Store: repo, Clock: testkit.FixedClock{Time: time.Now().UTC()}}
	credential, err := repo.FindLoginCredential(ctx, account.DefaultAdminEmail)
	require.NoError(t, err)
	require.Equal(t, account.DefaultInitialHash, credential.PasswordHash)
	require.Equal(t, "admin", credential.User.ResourceUsername)
	_, err = repo.FindEffectivePlatformAdmin(ctx, credential.User.ID, time.Now().UTC())
	require.NoError(t, err)
	// Use a test-only initial password to exercise login without copying the shipped credential.
	initial, next := "first-test-password", "second-test-password1"
	hash, err := account.HashPassword(initial)
	require.NoError(t, err)
	require.NoError(t, db.Table("login_accounts").Where("user_id = ?", credential.User.ID.String()).Update("password_hash", "initial:"+hash).Error)
	for _, name := range []string{"admin", account.DefaultAdminEmail} {
		_, raw, err := accounts.Login(ctx, name, initial)
		require.ErrorIs(t, err, account.ErrPasswordChangeRequired)
		require.Empty(t, raw)
	}
	_, _, err = accounts.Login(ctx, "admin", initial)
	var proof *account.InitialLogin
	require.ErrorAs(t, err, &proof)
	_, _, err = accounts.CompleteInitialLogin(ctx, proof, initial)
	require.ErrorIs(t, err, account.ErrInvalidInput)
	_, _, err = accounts.Login(ctx, "admin", "wrong")
	require.ErrorIs(t, err, account.ErrInvalidCredentials)
	var count int64
	require.NoError(t, db.Table("browser_sessions").Count(&count).Error)
	require.Zero(t, count)
	now := accounts.Clock.Now()
	require.ErrorIs(t, repo.UnlockInitialAdmin(ctx, now), persistence.ErrAccountVersion)
	_, raw, err := accounts.CompleteInitialLogin(ctx, proof, next)
	require.NoError(t, err)
	principal, err := accounts.Authenticate(ctx, raw)
	require.NoError(t, err)
	require.NotNil(t, principal.ProtectedUntil)
	require.True(t, now.Add(24*time.Hour).Equal(*principal.ProtectedUntil))
	require.NoError(t, repo.UnlockInitialAdmin(ctx, now))
	require.ErrorIs(t, repo.UnlockInitialAdmin(ctx, now), persistence.ErrAccountVersion)
	principal, err = accounts.Authenticate(ctx, raw)
	require.NoError(t, err)
	require.Nil(t, principal.ProtectedUntil)
	require.NoError(t, db.Table("account_events").Where("action = 'user.admin_unlock'").Count(&count).Error)
	require.Equal(t, int64(1), count)
	require.NoError(t, initialize(ctx, db, "", "", true))
	_, _, err = accounts.CompleteInitialLogin(ctx, proof, "another-test-password")
	require.ErrorIs(t, err, account.ErrInvalidCredentials)
	_, _, err = accounts.Login(ctx, "admin", initial)
	require.ErrorIs(t, err, account.ErrInvalidCredentials)
	_, _, err = accounts.Login(ctx, "admin", next)
	require.NoError(t, err)
}

func TestBootstrapCreatesLoginAtomically(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+uuid.NewString()+"?mode=memory&cache=shared&_foreign_keys=on"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { sqlDB.Close() })
	require.NoError(t, persistence.AutoMigrateForTest(db))
	ctx := context.Background()
	require.Error(t, initialize(ctx, db, "/missing/manifest", "/missing/password", true))
	manifest := bootstrap.Manifest{PlatformAdmin: true, GrantReference: "email-login-bootstrap"}
	manifest.User.ID, manifest.Team.ID = uuid.New(), uuid.New()
	manifest.User.Email, manifest.User.DisplayName = "admin@example.com", "Administrator"
	manifest.Team.Slug, manifest.Team.Name = "bootstrap-team", "Bootstrap team"
	hash, err := account.HashPassword("123456")
	require.NoError(t, err)
	require.NoError(t, db.Exec("CREATE TRIGGER reject_login BEFORE INSERT ON login_accounts BEGIN SELECT RAISE(ABORT, 'login unavailable'); END").Error)
	_, err = applyBootstrap(context.Background(), db, manifest, hash)
	require.Error(t, err)
	var count int64
	require.NoError(t, db.Table("users").Count(&count).Error)
	require.Zero(t, count)
	require.NoError(t, db.Exec("DROP TRIGGER reject_login").Error)
	_, err = applyBootstrap(context.Background(), db, manifest, hash)
	require.NoError(t, err)
	require.NoError(t, initialize(ctx, db, "/missing/manifest", "/missing/password", true))
	require.Error(t, initialize(ctx, db, "/missing/manifest", "/missing/password", false))
	_, err = applyBootstrap(ctx, db, manifest, hash)
	require.ErrorIs(t, err, bootstrap.ErrSchemaNotEmpty)
	accounts := account.Service{Store: persistence.NewRepository(db), Clock: testkit.FixedClock{Time: time.Now().UTC()}}
	_, _, err = accounts.Login(context.Background(), manifest.User.Email, "123456")
	require.NoError(t, err)
}
