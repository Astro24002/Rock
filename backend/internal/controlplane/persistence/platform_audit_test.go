package persistence

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"rock/internal/controlplane/account"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/team"
)

func TestPlatformAuditMergeAndCursor(t *testing.T) {
	db := newTestDB(t)
	r := NewRepository(db)
	actor := uuid.MustParse(seedUser(t, db, identity.UserStatusActive, "user@example.test").ID)
	tid := uuid.MustParse(seedTeam(t, db, "audit", team.TeamStatusActive).ID)
	at := time.Now().UTC().Add(-time.Minute).Truncate(time.Microsecond)
	ctx := t.Context()
	op := testOperation(actor.String(), "sentinel", at)
	op.CommandPayload = []byte(`{"password":"sentinel"}`)
	require.NoError(t, r.CreateOperation(ctx, op))
	for _, phase := range []string{"received", "active"} {
		require.NoError(t, db.Create(&environmentEvent{OperationID: op.ID, ActorID: actor, TeamID: &tid, Phase: phase, Action: "environment.create", Namespace: "sentinel", CreatedAt: at}).Error)
	}
	require.NoError(t, db.Create(&platformAuditResourceAccess{ID: uuid.NewString(), TeamID: tid.String(), ActorID: actor.String(), Namespace: "sentinel", Container: "sentinel", Outcome: "read", CreatedAt: at}).Error)
	require.NoError(t, db.Create(&telemetryLogAccess{ID: uuid.New(), TeamID: tid, ActorID: actor, WindowEnd: at, Outcome: "denied"}).Error)
	require.NoError(t, db.Create(&teamChangeRow{ID: uuid.NewString(), TeamID: tid.String(), ActorID: actor.String(), Version: 2, Action: "disable", CreatedAt: at}).Error)
	for range 2 {
		require.NoError(t, db.Create(&platformAuditEvent{ID: uuid.NewString(), ActorID: auditUUID(actor), TeamID: auditUUID(tid), Action: "secret.reveal", Result: "failed", CreatedAt: at}).Error)
	}
	f := AuditFilter{Scope: "admin", Viewer: actor, Limit: 1}
	var ids []string
	var cursor string
	for {
		page, err := r.PlatformAudit(ctx, f, cursor, "")
		require.NoError(t, err)
		require.Len(t, page.Items, 1)
		v := page.Items[0]
		if len(ids) > 0 {
			require.Greater(t, ids[len(ids)-1], v.ID)
		}
		ids = append(ids, v.ID)
		detail, err := r.PlatformAudit(ctx, f, "", v.ID)
		require.NoError(t, err)
		data, err := json.Marshal(detail)
		require.NoError(t, err)
		require.NotContains(t, string(data), "sentinel")
		cursor = page.NextCursor
		if cursor == "" {
			break
		}
		for _, other := range []AuditFilter{{Viewer: actor, Scope: "team", TeamID: tid, Limit: 1}, {Viewer: uuid.New(), Scope: "admin", Limit: 1}, {Viewer: actor, Scope: "admin", Limit: 1, Result: "failed"}} {
			_, err = r.PlatformAudit(ctx, other, cursor, "")
			require.ErrorIs(t, err, ErrAuditFilter)
		}
	}
	require.Len(t, ids, 8)
	f = AuditFilter{Viewer: actor, Scope: "admin", Team: "audit", User: "user", Type: "secret", Result: "failed", From: at, Until: at.Add(time.Second)}
	page, err := r.PlatformAudit(ctx, f, "", "")
	require.NoError(t, err)
	require.Len(t, page.Items, 2)
	f.Until = at
	f.From = at.Add(-time.Minute)
	page, err = r.PlatformAudit(ctx, f, "", "")
	require.NoError(t, err)
	require.Empty(t, page.Items)
}

func TestPlatformAuditLoginCursorAndPersonalScope(t *testing.T) {
	db := newTestDB(t)
	r := NewRepository(db)
	ctx := t.Context()
	actor, other := uuid.New(), uuid.New()
	at := time.Now().UTC().Truncate(time.Microsecond)
	for _, id := range []uuid.UUID{actor, other} {
		e := newAccountEvent(ctx, id.String(), id.String(), "login", "failed", at)
		e.Device = "sentinel"
		require.NoError(t, db.Create(e).Error)
	}
	require.NoError(t, db.Create(&platformAuditEvent{ID: uuid.NewString(), Action: "login", Result: "failed", CreatedAt: at}).Error)
	f := AuditFilter{Viewer: actor, Scope: "logins", Limit: 1, Result: "failed"}
	personal := AuditFilter{Viewer: actor, Scope: "personal", ActorID: other, Limit: 1, Result: "failed"}
	var cursor string
	var seen []string
	for {
		page, err := r.PlatformAudit(ctx, f, cursor, "")
		require.NoError(t, err)
		require.Len(t, page.Items, 1)
		v := page.Items[0]
		require.Empty(t, v.Device)
		require.NotContains(t, seen, v.ID)
		seen = append(seen, v.ID)
		_, err = r.PlatformAudit(ctx, personal, "", v.ID)
		if v.ActorID == actor.String() {
			require.NoError(t, err)
		} else {
			require.ErrorIs(t, err, gorm.ErrRecordNotFound)
		}
		cursor = page.NextCursor
		if cursor == "" {
			break
		}
		_, err = r.PlatformAudit(ctx, personal, cursor, "")
		require.ErrorIs(t, err, ErrAuditFilter)
		_, err = r.PlatformAudit(ctx, f, cursor, v.ID)
		require.ErrorIs(t, err, ErrAuditFilter)
	}
	require.Len(t, seen, 3)
	page, err := r.PlatformAudit(ctx, personal, "", "")
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	require.Equal(t, actor.String(), page.Items[0].ActorID)
	require.Empty(t, page.NextCursor)
}

func TestPlatformAuditTransactionAndWhitelist(t *testing.T) {
	db := newTestDB(t)
	r := NewRepository(db)
	actor := uuid.New()
	ctx := account.WithClient(t.Context(), account.Client{RequestID: uuid.NewString(), IP: "127.0.0.1"})
	in := PlatformAuditWrite{ActorID: actor, OperationID: uuid.New(), Action: "settings.security", Before: map[string]int{"session_hours": 24, "password": 99}, After: map[string]int{"session_hours": 12, "sentinel": 77}}
	err := db.Transaction(func(tx *gorm.DB) error {
		require.NoError(t, NewRepository(tx).AppendPlatformAudit(ctx, in))
		return errors.New("abort")
	})
	require.Error(t, err)
	var count int64
	require.NoError(t, db.Model(&platformAuditEvent{}).Count(&count).Error)
	require.Zero(t, count)
	for range 2 {
		require.NoError(t, r.AppendPlatformAudit(ctx, in))
	}
	var rows []platformAuditEvent
	require.NoError(t, db.Find(&rows).Error)
	require.Len(t, rows, 1)
	require.JSONEq(t, `{"session_hours":24}`, rows[0].SafeBefore)
	require.JSONEq(t, `{"session_hours":12}`, rows[0].SafeAfter)
	f := AuditFilter{Scope: "admin", Viewer: actor}
	page, err := r.PlatformAudit(ctx, f, "", "")
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	require.Empty(t, page.Items[0].Before)
	require.Equal(t, "127.0.0.1", page.Items[0].IP)
	require.Equal(t, account.ClientFrom(ctx).RequestID, page.Items[0].RequestID)
	page, err = r.PlatformAudit(ctx, f, "", page.Items[0].ID)
	require.NoError(t, err)
	require.Equal(t, 12, page.Items[0].After["session_hours"])
	require.Equal(t, 24, page.Items[0].Before["session_hours"])
}

func TestPlatformAuditRetention(t *testing.T) {
	db := newTestDB(t)
	r := NewRepository(db)
	ctx := t.Context()
	now := time.Now().UTC()
	policy, err := r.RetentionSettings(ctx)
	require.NoError(t, err)
	require.Equal(t, RetentionPolicy{LoginDays: 90, AuditDays: 180}, policy)
	require.NoError(t, db.Create(&platformSetting{Section: "retention", Version: 1, Payload: `{"login_days":2,"audit_days":5}`}).Error)
	actor := seedUser(t, db, identity.UserStatusActive, "audit@example.test").ID
	old := now.AddDate(0, 0, -8)
	for range auditBatchSize + 1 {
		require.NoError(t, db.Create(newAccountEvent(ctx, actor, actor, "login", "failed", now.AddDate(0, 0, -3))).Error)
	}
	for _, action := range []string{"user.update", "session.revoke", "logout"} {
		require.NoError(t, db.Create(newAccountEvent(ctx, actor, actor, action, "succeeded", old)).Error)
	}
	receipt := newAccountEvent(ctx, actor, actor, "login", "succeeded", old)
	receipt.KeyHash = make([]byte, 32)
	require.NoError(t, db.Create(receipt).Error)
	require.NoError(t, db.Create(newAccountEvent(ctx, actor, actor, "login", "succeeded", now)).Error)
	require.NoError(t, db.Create(&platformAuditResourceAccess{ID: uuid.NewString(), CreatedAt: old}).Error)
	require.NoError(t, db.Create(&platformAuditEvent{ID: uuid.NewString(), Action: "secret.reveal", Result: "failed", CreatedAt: now.AddDate(0, 0, -3)}).Error)
	require.NoError(t, r.CreateOperation(ctx, testOperation(actor, "key", old)))
	logins, events, err := r.pruneAuditBatch(ctx, now, RetentionPolicy{LoginDays: 2, AuditDays: 5})
	require.NoError(t, err)
	require.Equal(t, auditBatchSize, logins)
	require.Zero(t, events)
	require.NoError(t, r.prunePlatformAudit(ctx, now))
	for table, want := range map[string]int64{"account_events": 4, "operations": 1, "resource_log_access": 0, "platform_audit_events": 2} {
		var n int64
		require.NoError(t, db.Table(table).Count(&n).Error)
		require.Equal(t, want, n, table)
	}
	var cleanup platformAuditEvent
	require.NoError(t, db.Where("action='retention.cleanup'").Take(&cleanup).Error)
	require.JSONEq(t, `{"logins_deleted":1,"events_deleted":2}`, cleanup.SafeAfter)
	f := AuditFilter{Viewer: uuid.MustParse(actor), Scope: "admin"}
	page, err := r.PlatformAudit(ctx, f, "", "")
	require.NoError(t, err)
	require.Len(t, page.Items, 2)
	f.Scope = "personal"
	page, err = r.PlatformAudit(ctx, f, "", "")
	require.NoError(t, err)
	require.Len(t, page.Items, 1)
	_, err = r.PlatformAudit(ctx, f, "", "account:"+receipt.ID)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
}
