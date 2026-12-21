package persistence

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"rock/internal/controlplane/delivery"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/team"
	"rock/internal/controlplane/telemetry"
)

type telemetryProbe struct {
	calls  int
	scope  telemetry.Scope
	during func()
}

func (p *telemetryProbe) Query(_ context.Context, scope telemetry.Scope, start, end time.Time, logs bool) telemetry.Result {
	p.calls++
	p.scope = scope
	if p.during != nil {
		p.during()
	}
	v := telemetry.Result{Start: start, End: end}
	if logs {
		v.Logs = telemetry.Logs{Status: "ok", Lines: []telemetry.LogLine{{At: start, Text: "sample"}}}
	}
	return v
}

func TestTelemetryAuthorizationAndWindow(t *testing.T) {
	ctx := context.Background()
	db := newTestDB(t)
	now := time.Now().UTC().Add(-time.Minute)
	tid := seedTeam(t, db, "ops", team.TeamStatusActive).ID
	user := seedUser(t, db, identity.UserStatusActive, "signals@example.org")
	member := seedMembership(t, db, user.ID, tid, team.RoleDeveloper, team.MembershipStatusActive, now, nil)
	b := delivery.Binding{ID: uuid.New(), TeamID: uuid.MustParse(tid), ApplicationID: uuid.New(), EnvironmentID: uuid.New()}
	require.NoError(t, db.Create(&b).Error)
	rel := releaseRow{ID: uuid.New(), TeamID: b.TeamID, ApplicationID: b.ApplicationID, Revision: 7}
	require.NoError(t, db.Create(&rel).Error)
	for i, age := range []time.Duration{time.Hour, 30 * time.Minute, 0} {
		d := delivery.Deployment{ID: uuid.New(), TeamID: b.TeamID, BindingID: b.ID, ReleaseID: rel.ID, Generation: int64(i + 1), CreatedAt: now.Add(-age), UpdatedAt: now.Add(-age), Status: "succeeded"}
		if i == 1 {
			d.UpdatedAt = now
		}
		require.NoError(t, db.Create(&d).Error)
	}
	p := &telemetryProbe{}
	store := TelemetryStore{Repository: NewRepository(db), Source: p}
	req := TelemetryRequest{TeamID: b.TeamID, BindingID: b.ID, ActorID: uuid.MustParse(user.ID), MembershipID: uuid.MustParse(member.ID), Minutes: 15, Logs: true}
	other := req
	other.TeamID = uuid.New()
	_, err := store.QueryTelemetry(ctx, other)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	require.Zero(t, p.calls)
	result, err := store.QueryTelemetry(ctx, req)
	require.NoError(t, err)
	require.Equal(t, telemetry.Scope{TeamID: b.TeamID, ApplicationID: b.ApplicationID, EnvironmentID: b.EnvironmentID}, p.scope)
	require.Equal(t, 15*time.Minute, result.End.Sub(result.Start))
	require.Len(t, result.Deployments, 2)
	require.Equal(t, int64(3), result.Deployments[0].Generation)
	require.Equal(t, 7, result.Deployments[1].Revision)
	require.NotNil(t, result.Deployments[1].FinishedAt)
	require.Len(t, result.Logs.Lines, 1)
	p.during = func() {
		require.NoError(t, store.SetMembershipRoles(ctx, req.MembershipID, 1, team.RoleViewer, time.Now()))
	}
	result, err = store.QueryTelemetry(ctx, req)
	require.ErrorIs(t, err, delivery.ErrProtected)
	require.Empty(t, result.Logs.Lines)
	_, err = store.QueryTelemetry(ctx, req)
	require.ErrorIs(t, err, delivery.ErrProtected)
	require.Equal(t, 2, p.calls)
	var audit []string
	require.NoError(t, db.Model(&telemetryLogAccess{}).Pluck("outcome", &audit).Error)
	require.ElementsMatch(t, []string{"ok", "denied"}, audit)
	p.during = nil
	req.Logs = false
	_, err = store.QueryTelemetry(ctx, req)
	require.NoError(t, err)
	require.Equal(t, 3, p.calls)
	require.NoError(t, store.SetMembershipRoles(ctx, req.MembershipID, 2, team.RoleRelease, time.Now()))
	require.NoError(t, db.Migrator().DropTable(&telemetryLogAccess{}))
	req.Logs = true
	_, err = store.QueryTelemetry(ctx, req)
	require.Error(t, err)
	require.Equal(t, 3, p.calls)
}
