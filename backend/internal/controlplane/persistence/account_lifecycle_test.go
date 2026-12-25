package persistence

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"rock/internal/controlplane/account"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/team"
	"rock/internal/controlplane/testkit"
)

func TestAccountConcurrentAdminDemotion(t *testing.T) {
	checkConcurrentAdminDemotion(t, newTestDB(t))
}

func TestAccountUpgradeMariaDB(t *testing.T) {
	db, _ := testkit.DrillDB(t)
	var sessions, admins int64
	require.NoError(t, db.Raw("SELECT COUNT(*) FROM browser_sessions WHERE last_active_at=created_at AND device='' AND ip=''").Scan(&sessions).Error)
	require.Equal(t, int64(1), sessions)
	require.NoError(t, adminBinding(db, time.Now().UTC()).Count(&admins).Error)
	require.Zero(t, admins)
	checkConcurrentAdminDemotion(t, db)
}

func checkConcurrentAdminDemotion(t *testing.T, db *gorm.DB) {
	t.Helper()
	repo := NewRepository(db)
	now := time.Now().UTC()
	users := []userRow{seedUser(t, db, identity.UserStatusActive, "a@example.org"), seedUser(t, db, identity.UserStatusActive, "b@example.org")}
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, u := range users {
		seedPlatformRole(t, db, u.ID, team.PlatformRoleAdmin)
		go func(id uuid.UUID) {
			<-start
			grant := false
			_, err := repo.UpdateAccount(t.Context(), id, id, uuid.NewString(), "user.update", AccountUpdate{ExpectedVersion: 1, PlatformAdmin: &grant}, now)
			results <- err
		}(uuid.MustParse(u.ID))
	}
	close(start)
	first, second := <-results, <-results
	if first != nil {
		first, second = second, first
	}
	require.NoError(t, first)
	require.ErrorIs(t, second, ErrLastAdmin)
	var remaining int64
	require.NoError(t, adminBinding(db, now).Count(&remaining).Error)
	require.Equal(t, int64(1), remaining)
}

func TestAccountLoginLockoutAndRotationRollback(t *testing.T) {
	db := newTestDB(t)
	repo := NewRepository(db)
	defaults, err := account.Security(t.Context(), repo)
	require.NoError(t, err)
	require.Equal(t, account.DefaultSecurityPolicy(), defaults)
	require.NoError(t, db.Create(&platformSetting{Section: "security", Version: 2, Payload: `{"session_hours":2,"min_password_length":12,"max_failed_attempts":2,"lockout_minutes":20}`}).Error)
	u := seedUser(t, db, identity.UserStatusActive, "lock@example.org")
	now := time.Now().UTC().Truncate(time.Second)
	clock := &testkit.FixedClock{Time: now}
	ctx := t.Context()
	hash, err := account.HashPassword("original-123")
	require.NoError(t, err)
	require.NoError(t, repo.EnsureLoginAccount(ctx, uuid.MustParse(u.ID), hash, now))
	service := account.Service{Store: repo, Clock: clock}
	for _, password := range []string{"bad-1", "bad-2", "original-123"} {
		_, raw, err := service.Login(ctx, u.Email, password)
		require.ErrorIs(t, err, account.ErrInvalidCredentials)
		require.Empty(t, raw)
	}
	var cred loginAccountRow
	require.NoError(t, db.Take(&cred).Error)
	require.Equal(t, now.Add(20*time.Minute), *cred.LockedUntil)
	clock.Time = now.Add(20 * time.Minute)
	value, raw, err := service.Login(ctx, u.Email, "original-123")
	require.NoError(t, err)
	require.Equal(t, clock.Time.Add(2*time.Hour), value.ExpiresAt)
	user, err := repo.FindUser(ctx, value.UserID)
	require.NoError(t, err)
	_, _, err = service.ChangePassword(ctx, user, "original-123", "shorter-1", raw)
	require.ErrorIs(t, err, account.ErrInvalidInput)
	require.NoError(t, db.Exec("CREATE TRIGGER reject_rotation BEFORE INSERT ON browser_sessions BEGIN SELECT RAISE(ABORT, 'session unavailable'); END").Error)
	_, _, err = service.ChangePassword(ctx, user, "original-123", "replacement-23", raw)
	require.ErrorContains(t, err, "session unavailable")
	_, err = service.VerifyPassword(ctx, user, "original-123")
	require.NoError(t, err)
	clock.Time = clock.Time.Add(59 * time.Second)
	_, err = service.Resolve(ctx, raw)
	require.NoError(t, err)
	devices, err := repo.AccountDevices(ctx, user.ID, value.Hash, clock.Time)
	require.NoError(t, err)
	require.Equal(t, value.CreatedAt, devices[0].LastActiveAt)
	clock.Time = clock.Time.Add(time.Second)
	_, err = service.Resolve(ctx, raw)
	require.NoError(t, err)
	devices, err = repo.AccountDevices(ctx, user.ID, value.Hash, clock.Time)
	require.NoError(t, err)
	require.Equal(t, clock.Time, devices[0].LastActiveAt)
	clock.Time = value.ExpiresAt
	_, err = service.Resolve(ctx, raw)
	require.ErrorIs(t, err, account.ErrInvalidSession)
	require.NoError(t, db.Model(&platformSetting{}).Where("section = ?", "security").UpdateColumn("payload", "{}").Error)
	_, _, err = service.Login(ctx, u.Email, "original-123")
	require.ErrorIs(t, err, account.ErrPolicyUnavailable)
}
