package persistence

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/delivery"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/namespaceops"
	"rock/internal/controlplane/resources"
	"rock/internal/controlplane/team"
)

type envFake struct {
	uid                             uuid.UUID
	createErr, verifyErr, deleteErr error
	creates, deletes                int
	digest                          string
	onCreate, onInventory           func()
}

func (*envFake) Close()                 {}
func (*envFake) CheckName(string) error { return nil }
func (f *envFake) Create(context.Context, string, uuid.UUID) (uuid.UUID, error) {
	f.creates++
	if f.onCreate != nil {
		f.onCreate()
	}
	return f.uid, f.createErr
}
func (f *envFake) Verify(_ context.Context, _ string, id uuid.UUID, _ bool) error {
	if id != f.uid {
		return namespaceops.ErrChanged
	}
	return f.verifyErr
}
func (f *envFake) Inventory(ctx context.Context, n string, id uuid.UUID) (namespaceops.Inventory, error) {
	if f.onInventory != nil {
		f.onInventory()
	}
	return namespaceops.Inventory{Counts: map[string]int{"persistentvolumeclaims": 1}, Digest: f.digest}, f.Verify(ctx, n, id, true)
}
func (f *envFake) Delete(_ context.Context, n string, id uuid.UUID) error {
	f.deletes++
	if n != "demo-dev" || id != f.uid {
		return namespaceops.ErrChanged
	}
	return f.deleteErr
}

type envFixture struct {
	*EnvironmentLifecycle
	f                       *envFake
	tid, admin, member, dev uuid.UUID
}

func actorEnv(id uuid.UUID) EnvironmentActor {
	return EnvironmentActor{ID: id, RequestID: "req", Key: uuid.NewString()}
}
func envTest(t *testing.T) envFixture {
	t.Helper()
	db := newTestDB(t)
	if !db.Migrator().HasTable(&EnvironmentType{}) {
		require.NoError(t, MigrateEnvironmentLifecycle(db))
	}
	return seedEnvironmentFixture(t, db)
}

func seedEnvironmentFixture(t *testing.T, db *gorm.DB) envFixture {
	t.Helper()
	admin := seedUser(t, db, identity.UserStatusActive, "platform@example.org")
	member := seedUser(t, db, identity.UserStatusActive, "member@example.org")
	seedPlatformRole(t, db, admin.ID, team.PlatformRoleAdmin)
	tm := seedTeam(t, db, "demo", team.TeamStatusActive)
	seedMembership(t, db, member.ID, tm.ID, team.RoleAdmin, team.MembershipStatusActive, time.Now().Add(-time.Hour), nil)
	f := &envFake{uid: uuid.New(), digest: "initial"}
	s := NewEnvironmentLifecycle(NewRepository(db))
	s.connect = func() (namespaceAPI, error) { return f, nil }
	var dev EnvironmentType
	require.NoError(t, db.Where("slug='dev'").Take(&dev).Error)
	return envFixture{s, f, uuid.MustParse(tm.ID), uuid.MustParse(admin.ID), uuid.MustParse(member.ID), dev.ID}
}

func TestEnvironmentTypeVisibilityByOrigin(t *testing.T) {
	s := envTest(t)
	ctx := t.Context()
	require.NoError(t, s.db.Model(&EnvironmentType{}).Where("id=?", s.dev).Update("scope", "teams").Error)
	types, err := s.EnvironmentTypes(ctx, s.member, s.tid)
	require.NoError(t, err)
	require.Len(t, types, 4)
	for _, typ := range types {
		require.Equal(t, "global", typ.Scope)
	}
	scoped := EnvironmentTypeInput{Name: "Review", Scope: "teams", TeamIDs: []uuid.UUID{s.tid}}
	global := EnvironmentTypeInput{Name: "Development", Scope: "global"}
	_, err = s.SaveEnvironmentType(ctx, actorEnv(s.admin), s.dev, "", 1, scoped)
	require.ErrorIs(t, err, ErrEnvironmentInput)
	_, err = s.SaveEnvironmentType(ctx, actorEnv(s.admin), s.dev, "", 1, global)
	require.NoError(t, err)
	c, err := s.SaveEnvironmentType(ctx, actorEnv(s.admin), uuid.Nil, "qa", 0, scoped)
	require.NoError(t, err)
	_, err = s.SaveEnvironmentType(ctx, actorEnv(s.admin), c.ObjectID, "", 1, global)
	require.ErrorIs(t, err, ErrEnvironmentInput)
}

func TestEnvironmentTypesScopeAndReservation(t *testing.T) {
	s := envTest(t)
	ctx := t.Context()
	require.NoError(t, MigrateEnvironmentLifecycle(s.db))
	types, err := s.EnvironmentTypes(ctx, s.admin, uuid.Nil)
	require.NoError(t, err)
	require.Len(t, types, 4)
	_, err = s.DeleteEnvironmentType(ctx, actorEnv(s.admin), s.dev, 1)
	require.ErrorIs(t, err, ErrEnvironmentConflict)
	_, err = s.SetTeamEnvironmentTypes(ctx, actorEnv(s.admin), s.tid, []uuid.UUID{s.dev})
	require.ErrorIs(t, err, ErrEnvironmentInput)
	in := EnvironmentTypeInput{Name: "Review", Scope: "teams", TeamIDs: []uuid.UUID{s.tid, s.tid}}
	a := actorEnv(s.admin)
	_, err = s.SaveEnvironmentType(ctx, actorEnv(s.member), uuid.Nil, "qa", 0, in)
	require.ErrorIs(t, err, team.ErrPlatformRoleRequired)
	c, err := s.SaveEnvironmentType(ctx, a, uuid.Nil, "qa", 0, in)
	require.NoError(t, err)
	in.TeamIDs = in.TeamIDs[:1]
	again, err := s.SaveEnvironmentType(ctx, a, uuid.Nil, "qa", 0, in)
	require.NoError(t, err)
	require.Equal(t, c, again)
	_, err = s.SaveEnvironmentType(ctx, a, uuid.Nil, "qa2", 0, in)
	require.ErrorIs(t, err, ErrEnvironmentConflict)
	_, err = s.SaveEnvironmentType(ctx, actorEnv(s.admin), uuid.Nil, "qa", 0, in)
	require.ErrorIs(t, err, ErrEnvironmentConflict)
	other := seedTeam(t, s.db, "other", team.TeamStatusActive)
	seedMembership(t, s.db, s.member.String(), other.ID, team.RoleAdmin, team.MembershipStatusActive, time.Now().Add(-time.Hour), nil)
	_, err = s.Create(ctx, actorEnv(s.member), uuid.MustParse(other.ID), c.ObjectID, "")
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	_, err = s.Create(ctx, actorEnv(s.admin), s.tid, c.ObjectID, "")
	require.ErrorIs(t, err, team.ErrAccessDenied)
	types, err = s.EnvironmentTypes(ctx, s.member, s.tid)
	require.NoError(t, err)
	require.Len(t, types, 5)
	require.Empty(t, types[4].TeamIDs)
	require.Equal(t, "demo-qa", types[4].Namespace)
	started, resume := make(chan struct{}), make(chan struct{})
	s.f.onCreate = func() { close(started); <-resume }
	done := make(chan error, 1)
	go func() { _, err := s.Create(ctx, actorEnv(s.member), s.tid, c.ObjectID, ""); done <- err }()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("unexpected: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("no dispatch")
	}
	_, err = s.SetTeamEnvironmentTypes(ctx, actorEnv(s.admin), s.tid, []uuid.UUID{})
	require.ErrorIs(t, err, ErrEnvironmentConflict)
	_, err = s.DeleteEnvironmentType(ctx, actorEnv(s.admin), c.ObjectID, 1)
	require.ErrorIs(t, err, ErrEnvironmentConflict)
	_, err = s.Create(ctx, actorEnv(s.member), s.tid, c.ObjectID, "")
	require.ErrorIs(t, err, ErrEnvironmentConflict)
	grants, err := s.NamespaceGrants(ctx, s.tid)
	require.NoError(t, err)
	require.Empty(t, grants)
	close(resume)
	require.NoError(t, <-done)
	var e credential.DeliveryEnvironment
	require.NoError(t, s.db.Where("type_id=?", c.ObjectID).Take(&e).Error)
	require.False(t, e.AllowDirect())
	require.False(t, e.ApprovalStaging())
	in.TeamIDs = nil
	_, err = s.SaveEnvironmentType(ctx, actorEnv(s.admin), c.ObjectID, "", 1, in)
	require.ErrorIs(t, err, ErrEnvironmentConflict)
}

func (s envFixture) pending(t *testing.T) EnvironmentReclaim {
	t.Helper()
	ctx := t.Context()
	a := actorEnv(s.member)
	c, err := s.Create(ctx, a, s.tid, s.dev, " test ")
	require.NoError(t, err)
	again, err := s.Create(ctx, a, s.tid, s.dev, "test")
	require.NoError(t, err)
	require.Equal(t, c, again)
	require.Equal(t, 1, s.f.creates)
	g, err := s.OwnedNamespace(ctx, s.tid, c.ObjectID)
	require.NoError(t, err)
	require.Equal(t, s.f.uid, g.UID)
	require.ErrorIs(t, s.AssignNamespace(ctx, s.admin, g, true), resources.ErrDenied)
	require.ErrorIs(t, s.BindNamespace(ctx, s.member, s.tid, g.Namespace, g.Revision, nil), resources.ErrDenied)
	_, err = s.Retire(ctx, actorEnv(s.member), s.tid, c.ObjectID, 2, "demo-dev")
	require.ErrorIs(t, err, ErrEnvironmentConflict)
	b := delivery.Binding{ID: uuid.New(), TeamID: s.tid, EnvironmentID: c.ObjectID}
	require.NoError(t, s.db.Create(&b).Error)
	_, err = s.Retire(ctx, actorEnv(s.member), s.tid, c.ObjectID, 1, "demo-dev")
	require.ErrorIs(t, err, ErrEnvironmentConflict)
	require.NoError(t, s.db.Delete(&b).Error)
	_, err = s.Retire(ctx, actorEnv(s.member), s.tid, c.ObjectID, 1, "demo-dev")
	require.NoError(t, err)
	require.Zero(t, s.f.deletes)
	_, err = s.OwnedNamespace(ctx, s.tid, c.ObjectID)
	require.ErrorIs(t, err, resources.ErrDenied)
	_, err = s.Create(ctx, actorEnv(s.member), s.tid, s.dev, "")
	require.ErrorIs(t, err, ErrEnvironmentConflict)
	rows, err := s.Reclaims(ctx, s.admin, s.tid, "pending")
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, c.ObjectID, rows[0].EnvironmentID)
	return rows[0]
}

func TestEnvironmentReclaimAndRecreate(t *testing.T) {
	s := envTest(t)
	ctx := t.Context()
	row := s.pending(t)
	_, err := s.Preflight(ctx, actorEnv(s.member), row.ID)
	require.ErrorIs(t, err, team.ErrPlatformRoleRequired)
	p, err := s.Preflight(ctx, actorEnv(s.admin), row.ID)
	require.NoError(t, err)
	require.True(t, p.PVCRisk)
	checked, err := s.Reclaims(ctx, s.admin, s.tid, "pending")
	require.NoError(t, err)
	require.NotNil(t, checked[0].CheckedAt)
	require.Equal(t, p.Counts, checked[0].Counts)
	require.True(t, *checked[0].PVCRisk)
	s.f.digest = "changed"
	_, err = s.Confirm(ctx, actorEnv(s.admin), row.ID, p.PlanID, row.Name)
	require.ErrorIs(t, err, ErrEnvironmentConflict)
	require.Zero(t, s.f.deletes)
	s.f.digest = "initial"
	_, err = s.Confirm(ctx, actorEnv(s.admin), row.ID, p.PlanID, row.Name)
	require.ErrorIs(t, err, ErrEnvironmentConflict)
	p, err = s.Preflight(ctx, actorEnv(s.admin), row.ID)
	require.NoError(t, err)
	a := actorEnv(s.admin)
	c, err := s.Confirm(ctx, a, row.ID, p.PlanID, row.Name)
	require.NoError(t, err)
	require.Equal(t, "reclaiming", c.Status)
	again, err := s.Confirm(ctx, a, row.ID, p.PlanID, row.Name)
	require.NoError(t, err)
	require.Equal(t, c, again)
	_, err = s.Confirm(ctx, actorEnv(s.admin), row.ID, p.PlanID, row.Name)
	require.ErrorIs(t, err, ErrEnvironmentConflict)
	require.Equal(t, 1, s.f.deletes)
	for _, e := range []error{nil, namespaceops.ErrUnavailable} {
		s.f.verifyErr = e
		rows, err := s.Reclaims(ctx, s.admin, uuid.Nil, "")
		require.NoError(t, err)
		require.Equal(t, "reclaiming", rows[0].Status)
	}
	s.f.verifyErr = namespaceops.ErrAbsent
	rows, err := s.Reclaims(ctx, s.admin, uuid.Nil, "")
	require.NoError(t, err)
	require.Equal(t, "completed", rows[0].Status)
	s.f.verifyErr = nil
	s.f.uid = uuid.New()
	next, err := s.Create(ctx, actorEnv(s.member), s.tid, s.dev, "")
	require.NoError(t, err)
	require.NotEqual(t, row.EnvironmentID, next.ObjectID)
	g, err := s.OwnedNamespace(ctx, s.tid, next.ObjectID)
	require.NoError(t, err)
	require.Equal(t, s.f.uid, g.UID)
}

func TestEnvironmentCreateFailureAndRecovery(t *testing.T) {
	for _, failure := range []error{namespaceops.ErrExists, namespaceops.ErrUnavailable} {
		t.Run(failure.Error(), func(t *testing.T) {
			s := envTest(t)
			ctx := t.Context()
			s.f.createErr = failure
			a := actorEnv(s.member)
			for range 2 {
				_, err := s.Create(ctx, a, s.tid, s.dev, "")
				require.ErrorIs(t, err, failure)
			}
			require.Equal(t, 1, s.f.creates)
			require.Zero(t, s.f.deletes)
			rows, err := s.NamespaceGrants(ctx, s.tid)
			require.NoError(t, err)
			require.Empty(t, rows)
			reclaims, err := s.Reclaims(ctx, s.admin, uuid.Nil, "")
			require.NoError(t, err)
			require.Empty(t, reclaims)
		})
	}
	s := envTest(t)
	ctx := t.Context()
	require.NoError(t, s.db.Exec("CREATE TRIGGER fail_grant BEFORE INSERT ON namespace_grants BEGIN SELECT RAISE(ABORT,'offline'); END").Error)
	c, err := s.Create(ctx, actorEnv(s.member), s.tid, s.dev, "")
	require.Error(t, err)
	_, err = s.OwnedNamespace(ctx, s.tid, c.ObjectID)
	require.ErrorIs(t, err, resources.ErrDenied)
	require.NoError(t, s.db.Exec("DROP TRIGGER fail_grant").Error)
	require.NoError(t, s.db.Exec("UPDATE environment_commands SET updated_at=?", time.Now().Add(-time.Hour)).Error)
	s.recoverCreates(ctx)
	require.Equal(t, 1, s.f.creates)
	_, err = s.OwnedNamespace(ctx, s.tid, c.ObjectID)
	require.NoError(t, err)
}

func TestEnvironmentGuardInputs(t *testing.T) {
	s := envTest(t)
	ctx := t.Context()
	id := uuid.New()
	require.NoError(t, s.db.Create(&credential.DeliveryEnvironment{ID: id.String(), TeamID: s.tid.String(), Name: "demo-dev"}).Error)
	g := namespaceGrant{Namespace: "demo-dev", Team: s.tid, UID: s.f.uid, Environment: &id, Revision: uuid.New()}
	require.NoError(t, s.db.Create(&g).Error)
	_, err := s.OwnedNamespace(ctx, s.tid, id)
	require.ErrorIs(t, err, resources.ErrDenied)
	_, err = s.Retire(ctx, actorEnv(s.member), s.tid, id, 1, g.Namespace)
	require.ErrorIs(t, err, ErrEnvironmentConflict)
	_, err = s.Create(ctx, actorEnv(s.member), s.tid, s.dev, "")
	require.ErrorIs(t, err, ErrEnvironmentConflict)
	require.NoError(t, s.db.Model(&teamRow{}).Where("id=?", s.tid).Update("slug", strings.Repeat("a", 60)).Error)
	_, err = s.Create(ctx, actorEnv(s.member), s.tid, s.dev, "")
	require.ErrorIs(t, err, ErrEnvironmentInput)
	require.Zero(t, s.f.creates)
	require.Zero(t, s.f.deletes)
}

func TestEnvironmentTypesGrantReplace(t *testing.T) {
	s := envTest(t)
	ctx := t.Context()
	in := EnvironmentTypeInput{Name: "Review", Scope: "teams", TeamIDs: []uuid.UUID{s.tid, uuid.New()}}
	_, err := s.SaveEnvironmentType(ctx, actorEnv(s.admin), uuid.Nil, "review", 0, in)
	require.ErrorIs(t, err, ErrEnvironmentInput)
	in.TeamIDs = []uuid.UUID{s.tid}
	created, err := s.SaveEnvironmentType(ctx, actorEnv(s.admin), uuid.Nil, "review", 0, in)
	require.NoError(t, err)
	_, err = s.SetTeamEnvironmentTypes(ctx, actorEnv(s.admin), s.tid, []uuid.UUID{s.dev})
	require.ErrorIs(t, err, ErrEnvironmentInput)
	list, err := s.EnvironmentTypes(ctx, s.member, s.tid)
	require.NoError(t, err)
	require.Len(t, list, 5)
	_, err = s.SetTeamEnvironmentTypes(ctx, actorEnv(s.admin), s.tid, []uuid.UUID{})
	require.NoError(t, err)
	list, err = s.EnvironmentTypes(ctx, s.member, s.tid)
	require.NoError(t, err)
	require.Len(t, list, 4)
	_, err = s.SetTeamEnvironmentTypes(ctx, actorEnv(s.admin), s.tid, []uuid.UUID{created.ObjectID, created.ObjectID})
	require.NoError(t, err)
	_, err = s.SaveEnvironmentType(ctx, actorEnv(s.admin), created.ObjectID, "", 1, in)
	require.ErrorIs(t, err, ErrEnvironmentConflict)
	_, err = s.DeleteEnvironmentType(ctx, actorEnv(s.admin), created.ObjectID, 3)
	require.NoError(t, err)
	list, err = s.EnvironmentTypes(ctx, s.admin, uuid.Nil)
	require.NoError(t, err)
	require.Len(t, list, 4)
}

func TestEnvironmentReclaimRevalidation(t *testing.T) {
	for _, mode := range []string{"actor", "expired", "revoked", "new-grant", "unreachable", "replacement", "receipt-mismatch", "lost-delete"} {
		t.Run(mode, func(t *testing.T) {
			s := envTest(t)
			ctx := t.Context()
			row := s.pending(t)
			p, err := s.Preflight(ctx, actorEnv(s.admin), row.ID)
			require.NoError(t, err)
			a := actorEnv(s.admin)
			switch mode {
			case "actor":
				u := seedUser(t, s.db, identity.UserStatusActive, "second@example.org")
				seedPlatformRole(t, s.db, u.ID, team.PlatformRoleAdmin)
				a.ID = uuid.MustParse(u.ID)
			case "expired":
				require.NoError(t, s.db.Model(&environmentPlan{}).Where("id=?", p.PlanID).Update("expires_at", time.Now().Add(-time.Minute)).Error)
			case "revoked":
				s.f.onInventory = func() {
					require.NoError(t, s.db.Model(&userRow{}).Where("id=?", a.ID).Update("status", "disabled").Error)
				}
			case "new-grant":
				s.f.onInventory = func() {
					require.NoError(t, s.db.Create(&namespaceGrant{Team: s.tid, UID: s.f.uid, Namespace: row.Name, Revision: uuid.New()}).Error)
				}
			case "unreachable":
				s.f.verifyErr = namespaceops.ErrUnavailable
			case "replacement":
				s.f.uid = uuid.New()
			case "receipt-mismatch":
				s.f.uid = uuid.New()
				require.NoError(t, s.db.Model(&namespaceLifecycle{}).Where("id=?", row.ID).Update("uid", s.f.uid).Error)
				_, err = s.Preflight(ctx, a, row.ID)
				require.ErrorIs(t, err, gorm.ErrRecordNotFound)
			case "lost-delete":
				s.f.deleteErr = namespaceops.ErrUnavailable
			}
			_, err = s.Confirm(ctx, a, row.ID, p.PlanID, row.Name)
			require.Error(t, err)
			if mode == "lost-delete" {
				s.f.uid = uuid.New()
				rows, err := s.Reclaims(ctx, s.admin, uuid.Nil, "")
				require.NoError(t, err)
				require.Equal(t, "exception", rows[0].Status)
				_, _ = s.Confirm(ctx, a, row.ID, p.PlanID, row.Name)
				require.Equal(t, 1, s.f.deletes)
			} else {
				require.Zero(t, s.f.deletes)
			}
		})
	}
}
