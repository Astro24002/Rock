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
	t.Setenv("ROCK_CONTROL_PLANE_DATABASE_DSN", "rock:secret@tcp(localhost:3306)/rock")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	require.EqualError(t, run(ctx, []string{"-wait-database"}), "database not ready")
	require.ErrorContains(t, run(ctx, []string{"-wait-database", "-skip-initialized"}), "cannot be combined")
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
