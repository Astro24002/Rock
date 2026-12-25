package persistence

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/delivery"
	"rock/internal/controlplane/projectci"
)

func TestPlatformOverviewEnvironmentLifecycle(t *testing.T) {
	s := envTest(t)
	now := time.Now().UTC()
	for _, status := range []string{"active", "legacy", "creating", "exception", "conflict", "deleted"} {
		e := credential.DeliveryEnvironment{ID: uuid.NewString(), TeamID: s.tid.String(), Name: status, Status: status}
		require.NoError(t, s.db.Create(&e).Error)
	}
	got, err := s.PlatformOverview(t.Context(), now)
	require.NoError(t, err)
	require.EqualValues(t, 2, got.Environments)
	require.NoError(t, s.db.Model(&credential.DeliveryEnvironment{}).Where("status='legacy'").Update("deleted_at", now).Error)
	got, err = s.PlatformOverview(t.Context(), now)
	require.NoError(t, err)
	require.EqualValues(t, 1, got.Environments)

	require.NoError(t, s.db.Exec("UPDATE team_memberships SET expires_at = ?", now).Error)
	a := s.PlatformActions(t.Context(), s.admin, now, true)
	require.True(t, *a.FirstTeam)
	require.False(t, *a.FirstMember)
}

func TestPlatformStatusActions(t *testing.T) {
	s := envTest(t)
	ctx, now := t.Context(), time.Now().UTC()
	a := s.PlatformActions(ctx, s.admin, now, false)
	require.Nil(t, a.RuntimeIssues)
	require.Nil(t, a.PasswordChanged)
	require.True(t, *a.FirstTeam && *a.FirstMember)
	require.Zero(t, *a.PendingReclaims)
	require.NoError(t, s.EnsureLoginAccount(ctx, s.admin, "initial:private", now))
	require.False(t, *s.PlatformActions(ctx, s.admin, now, true).PasswordChanged)
	require.NoError(t, s.db.Model(&loginAccountRow{}).Where("user_id=?", s.admin).Update("password_hash", "private").Error)
	s.pending(t)
	a = s.PlatformActions(ctx, s.admin, now, true)
	require.True(t, *a.PasswordChanged)
	require.EqualValues(t, 1, *a.PendingReclaims)
	require.Zero(t, *a.RuntimeIssues)
	require.Zero(t, *a.RuntimeUnknown)
	data, err := json.Marshal(a)
	require.NoError(t, err)
	for _, value := range []string{"private", "demo", s.admin.String(), s.tid.String(), "@"} {
		require.NotContains(t, string(data), value)
	}
	require.NoError(t, s.db.Model(&teamRow{}).Where("id=?", s.tid).Update("deleted_at", now).Error)
	totals, err := s.PlatformOverview(ctx, now)
	require.NoError(t, err)
	require.Zero(t, totals.Teams)
	require.Zero(t, totals.Environments)
	a = s.PlatformActions(ctx, s.admin, now, true)
	require.False(t, *a.FirstTeam || *a.FirstMember)
	require.NoError(t, s.db.Migrator().DropTable("environment_events"))
	a = s.PlatformActions(ctx, s.admin, now, true)
	require.Nil(t, a.PendingReclaims)
	require.NotNil(t, a.FirstTeam)
}

func TestPlatformStatusRuntimeAndSchema(t *testing.T) {
	db := newTestDB(t)
	r := NewRepository(db)
	now := time.Now().UTC()
	_, _, err := r.PlatformSchema(t.Context())
	require.Error(t, err)
	require.NoError(t, db.Exec("CREATE TABLE schema_migrations (version INTEGER,dirty BOOLEAN)").Error)
	require.NoError(t, db.Exec("INSERT INTO schema_migrations VALUES (62,1)").Error)
	v, dirty, err := r.PlatformSchema(t.Context())
	require.NoError(t, err)
	require.True(t, dirty)
	require.EqualValues(t, 62, v)
	for _, tc := range []struct {
		health string
		age    time.Duration
		gen    int64
	}{
		{"degraded", 0, 2}, {"drifted", 0, 2}, {"healthy", 0, 2}, {"drifted", 90 * time.Second, 2}, {"healthy", -time.Second, 2}, {"degraded", 0, 1},
	} {
		b := delivery.Binding{ID: uuid.New(), TeamID: uuid.New(), Generation: 2}
		require.NoError(t, db.Create(&b).Error)
		require.NoError(t, db.Create(&delivery.Deployment{ID: uuid.New(), TeamID: b.TeamID, BindingID: b.ID, Generation: 2}).Error)
		at := now.Add(-tc.age)
		sample, err := json.Marshal(delivery.RuntimeState{Health: tc.health, LastSuccess: &at})
		require.NoError(t, err)
		require.NoError(t, db.Create(&runtimeRow{TeamID: b.TeamID, BindingID: b.ID, Generation: tc.gen, Sample: sample}).Error)
	}
	issues, unknown := r.runtimeCounts(t.Context(), now)
	require.EqualValues(t, 2, *issues)
	require.EqualValues(t, 3, *unknown)
	require.NoError(t, db.Exec(`UPDATE runtime_observations SET sample=?`, `{"health":"degraded","error":"private","last_success_at":"`+now.Format(time.RFC3339Nano)+`"}`).Error)
	issues, unknown = r.runtimeCounts(t.Context(), now)
	require.Zero(t, *issues)
	require.EqualValues(t, 6, *unknown)
	require.NoError(t, db.Migrator().DropTable("runtime_observations"))
	issues, unknown = r.runtimeCounts(t.Context(), now)
	require.Nil(t, issues)
	require.Nil(t, unknown)
}

func TestPlatformStatusTasks(t *testing.T) {
	r := taskRecorder{tasks: map[string]PlatformTask{}}
	now := time.Now().UTC()
	read := func(at time.Time) PlatformTask { return r.snapshot(at, false, false)[0] }
	initial := read(now)
	require.Equal(t, "unknown", initial.State)
	require.Nil(t, initial.Failures)
	r.record(initial.Name, now, now.Add(time.Minute), projectci.ErrNoWork)
	require.Equal(t, "ok", read(now).State)
	for i := 1; i <= 3; i++ {
		r.record(initial.Name, now.Add(time.Second), now.Add(time.Minute), errors.New("secret"))
		task := read(now.Add(time.Second))
		require.Equal(t, i, *task.Failures)
		require.Equal(t, now, *task.LastSuccess)
	}
	require.Equal(t, "error", read(now.Add(time.Second)).State)
	r.record(initial.Name, now, now.Add(time.Minute), nil)
	require.Equal(t, 3, *read(now.Add(time.Second)).Failures, "late reports must not overwrite a newer heartbeat")
	r.record(initial.Name, now.Add(2*time.Second), now.Add(time.Minute), nil)
	require.Zero(t, *read(now.Add(2 * time.Second)).Failures)
	require.Equal(t, "OVERDUE", read(now.Add(3*time.Minute)).Reason)
	for _, task := range r.snapshot(now, false, false) {
		if task.Name == "runtime_observer" || task.Name == "deployment" {
			require.Equal(t, "disabled", task.State)
		}
	}
}
