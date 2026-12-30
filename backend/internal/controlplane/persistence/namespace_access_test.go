package persistence

import (
	"context"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"rock/internal/controlplane/resources"
	"rock/internal/controlplane/team"
)

type namespaceFixture []resources.Namespace

func (f namespaceFixture) DiscoverNamespaces(_ context.Context, name string) ([]resources.Namespace, error) {
	if name == "" {
		return f, nil
	}
	for _, ns := range f {
		if ns.Name == name {
			return []resources.Namespace{ns}, nil
		}
	}
	return nil, resources.ErrChanged
}

func TestIndependentNamespaceGrant(t *testing.T) {
	checkIndependentNamespaceGrant(t, envTest(t))
}

// SQLite drops FOR UPDATE. Exercise the same commands against the migrated
// PostgreSQL schema in the disposable database from drill-postgresql.sh.
func TestPostgresNamespaceAccess(t *testing.T) {
	dsn := os.Getenv("ROCK_TEST_POSTGRES_URL")
	if dsn == "" {
		t.Skip("requires dev/k3s/drill-postgresql.sh")
	}
	db, err := gorm.Open(postgres.Open(dsn))
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { pool.Close() })
	for name, check := range map[string]func(*testing.T, envFixture){
		"independent": checkIndependentNamespaceGrant,
		"managed":     checkManagedNamespace,
	} {
		t.Run(name, func(t *testing.T) {
			tx := db.Begin()
			require.NoError(t, tx.Error)
			defer tx.Rollback()
			check(t, seedEnvironmentFixture(t, tx))
		})
	}
}

func checkIndependentNamespaceGrant(t *testing.T, s envFixture) {
	ctx := t.Context()
	other := uuid.MustParse(seedTeam(t, s.db, "other", team.TeamStatusActive).ID)
	uid := uuid.New()
	api := namespaceFixture{{Name: "standalone", UID: uid}, {Name: "rock", UID: uuid.New(), Reserved: true}, {Name: "closing", UID: uuid.New(), Protected: true}}
	get := func(api NamespaceDiscovery, status string) NamespaceAccess {
		t.Helper()
		inv, err := s.NamespaceInventory(ctx, s.admin, api, "standalone")
		require.NoError(t, err)
		require.Len(t, inv.Items, 1)
		row := inv.Items[0]
		require.Equal(t, status, row.Status)
		require.Empty(t, row.EnvironmentID)
		return row
	}
	_, err := s.NamespaceInventory(ctx, s.member, api, "")
	require.ErrorIs(t, err, team.ErrPlatformRoleRequired)
	_, err = s.GrantExternalNamespace(ctx, actorEnv(s.member), api, "standalone", uid, s.tid)
	require.ErrorIs(t, err, team.ErrPlatformRoleRequired)
	for _, ns := range api[1:] {
		_, err = s.GrantExternalNamespace(ctx, actorEnv(s.admin), api, ns.Name, ns.UID, s.tid)
		require.ErrorIs(t, err, ErrEnvironmentConflict)
	}
	get(api, "available")
	a := actorEnv(s.admin)
	receipt, err := s.GrantExternalNamespace(ctx, a, api, "standalone", uid, s.tid)
	require.NoError(t, err)
	row := get(api, "assigned")
	require.Empty(t, row.TeamID)
	require.Len(t, row.Grants, 1)
	require.Equal(t, s.tid.String(), row.Grants[0].TeamID)
	require.NotEmpty(t, row.Grants[0].TeamName)
	grant, err := s.CreationGrant(ctx, s.tid, "standalone")
	require.NoError(t, err)
	require.Nil(t, grant.Environment)
	require.Equal(t, grant.Revision.String(), row.Grants[0].Revision)
	_, err = s.CreationGrant(ctx, other, "standalone")
	require.ErrorIs(t, err, resources.ErrDenied)
	_, err = s.GrantExternalNamespace(ctx, actorEnv(s.admin), api, "standalone", uid, s.tid)
	require.ErrorIs(t, err, ErrEnvironmentConflict)
	_, err = s.GrantExternalNamespace(ctx, actorEnv(s.admin), api, "standalone", uid, other)
	require.NoError(t, err)
	second, err := s.CreationGrant(ctx, other, "standalone")
	require.NoError(t, err)
	require.NotEqual(t, grant.Revision, second.Revision)
	require.Len(t, get(api, "assigned").Grants, 2)
	require.ErrorIs(t, s.BindNamespace(ctx, s.member, s.tid, "standalone", grant.Revision, nil), resources.ErrDenied)
	require.ErrorIs(t, s.AssignNamespace(ctx, s.admin, grant, true), resources.ErrDenied)
	newUID := uuid.New()
	replacement := namespaceFixture{{Name: "standalone", UID: newUID}}
	third := uuid.MustParse(seedTeam(t, s.db, "third", team.TeamStatusActive).ID)
	_, err = s.GrantExternalNamespace(ctx, actorEnv(s.admin), replacement, "standalone", newUID, third)
	require.ErrorIs(t, err, ErrEnvironmentConflict)
	_, err = s.RevokeExternalNamespace(ctx, actorEnv(s.member), "standalone", grant.Revision)
	require.ErrorIs(t, err, team.ErrPlatformRoleRequired)
	get(namespaceFixture{{Name: "standalone", UID: uuid.New()}}, "stale")
	get(nil, "unknown")
	revoke := actorEnv(s.admin)
	result, err := s.RevokeExternalNamespace(ctx, revoke, "standalone", grant.Revision)
	require.NoError(t, err)
	again, err := s.GrantExternalNamespace(ctx, a, api, "standalone", uid, s.tid)
	require.NoError(t, err)
	require.Equal(t, receipt, again)
	_, err = s.CreationGrant(ctx, s.tid, "standalone")
	require.ErrorIs(t, err, resources.ErrDenied)
	_, err = s.RevokeExternalNamespace(ctx, actorEnv(s.admin), "standalone", grant.Revision)
	require.ErrorIs(t, err, ErrEnvironmentConflict)
	again, err = s.RevokeExternalNamespace(ctx, revoke, "standalone", grant.Revision)
	require.NoError(t, err)
	require.Equal(t, result, again)
	remaining := get(api, "assigned")
	require.Len(t, remaining.Grants, 1)
	require.Equal(t, other.String(), remaining.Grants[0].TeamID)
	require.Equal(t, second.Revision.String(), remaining.Grants[0].Revision)
	_, err = s.RevokeExternalNamespace(ctx, actorEnv(s.admin), "standalone", second.Revision)
	require.NoError(t, err)
	require.Empty(t, get(api, "available").Grants)
	var count int64
	require.NoError(t, s.db.Model(&environmentEvent{}).Where("namespace=? AND namespace_uid=? AND team_id=? AND phase='succeeded'", "standalone", uid, s.tid).Count(&count).Error)
	require.EqualValues(t, 2, count)
}

func TestIndependentNamespaceExcludesManaged(t *testing.T) {
	checkManagedNamespace(t, envTest(t))
}

func checkManagedNamespace(t *testing.T, s envFixture) {
	ctx := t.Context()
	api := namespaceFixture{{Name: "demo-dev", UID: s.f.uid}}
	env, err := s.Create(ctx, actorEnv(s.member), s.tid, s.dev, "")
	require.NoError(t, err)
	grants, err := s.NamespaceGrants(ctx, s.tid)
	require.NoError(t, err)
	require.Len(t, grants, 1)
	_, err = s.RevokeExternalNamespace(ctx, actorEnv(s.admin), "demo-dev", grants[0].Revision)
	require.ErrorIs(t, err, ErrEnvironmentConflict)
	for _, status := range []string{"managed", "pending"} {
		inv, err := s.NamespaceInventory(ctx, s.admin, api, "")
		require.NoError(t, err)
		require.Len(t, inv.Items, 1)
		require.Equal(t, status, inv.Items[0].Status)
		require.Equal(t, env.ObjectID.String(), inv.Items[0].EnvironmentID)
		require.Equal(t, "demo-dev", inv.Items[0].EnvironmentName)
		if status == "managed" {
			require.Len(t, inv.Items[0].Grants, 1)
			require.Empty(t, inv.Items[0].Grants[0].Revision)
		} else {
			require.Empty(t, inv.Items[0].Grants)
		}
		other := uuid.MustParse(seedTeam(t, s.db, status, team.TeamStatusActive).ID)
		_, err = s.GrantExternalNamespace(ctx, actorEnv(s.admin), api, "demo-dev", s.f.uid, other)
		require.ErrorIs(t, err, ErrEnvironmentConflict)
		if status == "managed" {
			_, err = s.Retire(ctx, actorEnv(s.member), s.tid, env.ObjectID, 1, "demo-dev")
			require.NoError(t, err)
		}
	}
	pending, err := s.Reclaims(ctx, s.admin, s.tid, "pending")
	require.NoError(t, err)
	require.Len(t, pending, 1)
	plan, err := s.Preflight(ctx, actorEnv(s.admin), pending[0].ID)
	require.NoError(t, err)
	require.Equal(t, "demo-dev", plan.Name)
	require.Zero(t, s.f.deletes)
}
