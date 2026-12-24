package persistence

import (
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/resources"
	"rock/internal/controlplane/team"
)

func TestEditReceiptsMatchExactScopeAndVersion(t *testing.T) {
	db := newTestDB(t)
	r := NewRepository(db)
	ctx := t.Context()
	g := resources.Grant{Namespace: "qa", Team: uuid.New(), UID: uuid.New(), Revision: uuid.New()}
	require.NoError(t, db.Create((*namespaceGrant)(&g)).Error)
	uid := uuid.New()
	actor := seedUser(t, db, identity.UserStatusActive, "editor@example.com")
	now := time.Now().UTC()
	s := resources.Snapshot{Kind: "services", Name: "api", UID: uid, Scope: resources.HistoryScope(g, "services", "api", uid), ObservedAt: now, ResourceVersion: "20", Digest: "new", Ciphertext: []byte("encrypted")}
	require.NoError(t, r.Capture(ctx, g, s))
	for i, rv := range []string{"20", "21", "22", "23", "24"} {
		items, err := json.Marshal([]resources.EditReceipt{{Action: "edit", Kind: "Service", Name: "api", UID: uid.String(), AfterVersion: rv, Fields: []string{"port:0/port"}}})
		require.NoError(t, err)
		record := resources.ResourceSubmission{ID: uuid.New(), ActorID: uuid.MustParse(actor.ID), TeamID: g.Team, NamespaceUID: g.UID, Namespace: g.Namespace, Items: string(items), Status: "updated"}
		switch i {
		case 2:
			record.TeamID = uuid.New()
		case 3:
			record.NamespaceUID = uuid.New()
		case 4:
			record.Status = "failed"
		}
		require.NoError(t, db.Create(&record).Error)
	}
	result, err := r.ReadHistory(ctx, g, "services", "api", uid, 0, now)
	require.NoError(t, err)
	require.Len(t, result.Versions, 1)
	require.NotNil(t, result.Versions[0].Edit)
	require.Equal(t, "20", result.Versions[0].Edit.Version)
	require.NotEmpty(t, result.Versions[0].Edit.Actor)
	require.Len(t, result.Unobserved, 1)
	require.Equal(t, "21", result.Unobserved[0].Version)
	require.NoError(t, r.RemoveObject(ctx, g, s.Kind, uid, now))
	result, err = r.ReadHistory(ctx, g, "services", "api", uid, 0, now.AddDate(0, 0, 7))
	require.NoError(t, err)
	require.Empty(t, result.Unobserved)
}

func TestHistoryRetention(t *testing.T) {
	db := newTestDB(t)
	r := NewRepository(db)
	ctx := t.Context()
	g := resources.Grant{Namespace: "qa", Team: uuid.New(), UID: uuid.New(), Revision: uuid.New()}
	require.NoError(t, db.Create((*namespaceGrant)(&g)).Error)
	p, err := r.HistoryPolicy(ctx)
	require.NoError(t, err)
	require.Equal(t, resources.HistoryPolicy{Versions: 10, Days: 14, DeletedDays: 7}, p)
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	uid := uuid.New()
	kind, name := "deployments", "api"
	s := resources.Snapshot{Kind: kind, Name: name, UID: uid, Scope: resources.HistoryScope(g, kind, name, uid), Ciphertext: []byte("sealed")}
	for i := 1; i <= 12; i++ {
		s.ObservedAt = start.Add(time.Duration(i) * time.Hour)
		s.Digest = strconv.Itoa(i)
		require.NoError(t, r.Capture(ctx, g, s))
		require.NoError(t, r.Capture(ctx, g, s))
	}
	read := func(g resources.Grant, uid uuid.UUID, now time.Time) resources.HistoryResult {
		h, err := r.ReadHistory(ctx, g, kind, name, uid, 0, now)
		require.NoError(t, err)
		return h
	}
	count := func(n int64) {
		var got int64
		require.NoError(t, db.Model(&resources.Snapshot{}).Count(&got).Error)
		require.Equal(t, n, got)
	}
	count(10)
	h := read(g, uid, s.ObservedAt)
	require.Len(t, h.Versions, 10)
	require.Equal(t, "12", h.Versions[0].Digest)
	require.Equal(t, "3", h.Versions[9].Digest)
	require.Nil(t, h.Versions[0].Ciphertext)
	full, err := r.ReadHistory(ctx, g, kind, name, uid, h.Versions[1].ID, s.ObservedAt)
	require.NoError(t, err)
	require.Equal(t, s.Ciphertext, full.Versions[0].Ciphertext)
	other := g
	other.Team = uuid.New()
	require.Empty(t, read(other, uid, s.ObservedAt).Versions)
	require.ErrorIs(t, r.Capture(ctx, other, s), resources.ErrDenied)
	require.Empty(t, read(g, uuid.New(), s.ObservedAt).Versions)
	require.Len(t, read(g, uid, s.ObservedAt.AddDate(0, 0, 14).Add(-time.Second)).Versions, 1)
	require.Empty(t, read(g, uid, s.ObservedAt.AddDate(0, 0, 14)).Versions)
	admin := seedUser(t, db, identity.UserStatusActive, "history@example.com")
	seedPlatformRole(t, db, admin.ID, team.PlatformRoleAdmin)
	p.Versions = 2
	require.ErrorIs(t, r.SetHistoryPolicy(ctx, uuid.New(), p), resources.ErrDenied)
	require.NoError(t, r.SetHistoryPolicy(ctx, uuid.MustParse(admin.ID), p))
	require.Len(t, read(g, uid, s.ObservedAt).Versions, 2)
	require.NoError(t, r.PruneHistory(ctx, s.ObservedAt))
	count(2)
	removed := s.ObservedAt.Add(time.Hour)
	require.NoError(t, r.MarkMissing(ctx, g, kind, map[uuid.UUID]bool{uid: true}, removed))
	require.Nil(t, read(g, uid, removed).DeletedAt)
	require.NoError(t, r.MarkMissing(ctx, g, kind, map[uuid.UUID]bool{}, removed))
	require.NoError(t, r.RemoveObject(ctx, g, kind, uid, removed.Add(time.Hour)))
	deadline := removed.AddDate(0, 0, 7)
	require.Len(t, read(g, uid, deadline.Add(-time.Second)).Versions, 2)
	require.Empty(t, read(g, uid, deadline).Versions)
	s.UID = uuid.New()
	s.Scope = resources.HistoryScope(g, kind, name, s.UID)
	s.ObservedAt = removed
	require.NoError(t, r.Capture(ctx, g, s))
	require.NoError(t, r.PruneHistory(ctx, deadline))
	count(1)
	require.NoError(t, r.PruneHistory(ctx, removed.AddDate(0, 0, 14)))
	s.ObservedAt = removed.AddDate(0, 0, 15)
	require.NoError(t, r.Capture(ctx, g, s))
	count(0)
}
