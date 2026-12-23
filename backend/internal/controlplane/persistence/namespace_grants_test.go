package persistence

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/resources"
	"rock/internal/controlplane/team"
)

func TestNamespaceGrantLifecycle(t *testing.T) {
	db := newTestDB(t)
	r := NewRepository(db)
	ctx := t.Context()
	user := seedUser(t, db, identity.UserStatusActive, "platform@example.com")
	seedPlatformRole(t, db, user.ID, team.PlatformRoleAdmin)
	admin := uuid.MustParse(user.ID)
	a := uuid.MustParse(seedTeam(t, db, "first", team.TeamStatusActive).ID)
	b := uuid.MustParse(seedTeam(t, db, "second", team.TeamStatusActive).ID)
	member := uuid.MustParse(seedUser(t, db, identity.UserStatusActive, "member@example.com").ID)
	seedMembership(t, db, member.String(), a.String(), team.RoleAdmin, team.MembershipStatusActive, time.Now().Add(-time.Hour), nil)
	grant := resources.Grant{Namespace: "demo", UID: uuid.New(), Team: a}
	load := func() ([]resources.Grant, error) { return []resources.Grant{grant}, nil }
	require.NoError(t, r.EnsurePlatformTeam(ctx, time.Now().UTC(), resources.New("").Namespaces))
	var platform teamRow
	require.NoError(t, db.Where("platform_marker=1").Take(&platform).Error)
	invalid := resources.Grant{Namespace: "other", UID: uuid.New(), Team: uuid.MustParse(platform.ID)}
	require.ErrorIs(t, r.AssignNamespace(ctx, admin, invalid, false), resources.ErrDenied)
	require.ErrorIs(t, r.ImportNamespacePolicy(ctx, func() ([]resources.Grant, error) {
		return []resources.Grant{grant, invalid}, nil
	}), resources.ErrDenied)
	// No partial grants or completion marker survive the failed import.
	require.NoError(t, r.ImportNamespacePolicy(ctx, load))
	reader := resources.NewManaged(r)
	read := func(id uuid.UUID) resources.Grant {
		rows, err := r.NamespaceGrants(ctx, id)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		return rows[0]
	}
	initial := read(a)
	_, err := r.CreationGrant(ctx, a, "demo")
	require.NoError(t, err)
	_, err = r.CreationGrant(ctx, b, "demo")
	require.ErrorIs(t, err, resources.ErrDenied)
	require.NotEqual(t, uuid.Nil, initial.Revision)
	require.ErrorIs(t, r.AssignNamespace(ctx, member, initial, true), resources.ErrDenied)
	require.ErrorIs(t, r.AssignNamespace(ctx, admin, grant, false), resources.ErrChanged)
	env := uuid.New()
	require.NoError(t, db.Create(&credential.DeliveryEnvironment{ID: env.String(), TeamID: a.String(), Name: "qa"}).Error)
	foreign := uuid.New()
	require.NoError(t, db.Create(&credential.DeliveryEnvironment{ID: foreign.String(), TeamID: b.String(), Name: "qa"}).Error)
	require.ErrorIs(t, r.BindNamespace(ctx, member, a, "demo", initial.Revision, &foreign), resources.ErrDenied)
	require.NoError(t, r.BindNamespace(ctx, member, a, "demo", initial.Revision, &env))
	require.Equal(t, &env, read(a).Environment)
	s := NewProjectCIStore(r, nil)
	require.ErrorIs(t, s.WriteEnvironment(ctx, a, env, "", "", "", true), credential.ErrDeploymentConflict)
	require.ErrorIs(t, r.AssignNamespace(ctx, admin, initial, true), resources.ErrChanged)
	transfer := read(a)
	transfer.Team = b
	require.NoError(t, r.AssignNamespace(ctx, admin, transfer, false))
	require.Nil(t, read(b).Environment)
	_, err = r.CreationGrant(ctx, a, "demo")
	require.ErrorIs(t, err, resources.ErrDenied)
	require.NoError(t, s.WriteEnvironment(ctx, a, env, "", "", "", true))
	names, err := reader.Namespaces(a)
	require.NoError(t, err)
	require.Empty(t, names)
	require.ErrorIs(t, r.BindNamespace(ctx, member, a, "demo", read(b).Revision, nil), resources.ErrDenied)
	require.NoError(t, r.AssignNamespace(ctx, admin, read(b), true))
	require.NoError(t, r.ImportNamespacePolicy(ctx, load))
	rows, err := r.NamespaceGrants(ctx, uuid.Nil)
	require.NoError(t, err)
	require.Empty(t, rows)
	var events []namespaceGrantEvent
	require.NoError(t, db.Find(&events).Error)
	require.Len(t, events, 4)
}

func TestCreationGrantEnvironment(t *testing.T) {
	db := newTestDB(t)
	r := NewRepository(db)
	id := uuid.MustParse(seedTeam(t, db, "demo", team.TeamStatusActive).ID)
	env := uuid.New()
	row := namespaceGrant{Team: id, Namespace: "dev", UID: uuid.New(), Revision: uuid.New(), Environment: &env}
	require.NoError(t, db.Create(&credential.DeliveryEnvironment{ID: env.String(), TeamID: id.String(), Name: "qa"}).Error)
	require.NoError(t, db.Create(&row).Error)
	for _, tc := range []struct {
		protection, access string
		allowed            bool
	}{
		{"development", "normal", true}, {"test", "normal", true}, {"staging", "normal", true},
		{"unknown", "normal", false}, {"production", "normal", false},
		{"test", "protected", false}, {"staging", "approval", false},
	} {
		require.NoError(t, db.Model(&credential.DeliveryEnvironment{}).Where("id=?", env.String()).
			Updates(map[string]any{"protection": tc.protection, "access_level": tc.access}).Error)
		_, err := r.CreationGrant(t.Context(), id, row.Namespace)
		if tc.allowed {
			require.NoError(t, err)
		} else {
			require.ErrorIs(t, err, resources.ErrCreationProtected)
		}
	}
}

func TestCreationReceipt(t *testing.T) {
	ctx := t.Context()
	r := NewRepository(newTestDB(t))
	plan := resources.ResourceSubmission{ID: uuid.New(), TeamID: uuid.New(), ActorID: uuid.New(), MembershipID: uuid.New(), Namespace: "dev", NamespaceUID: uuid.New(), Revision: uuid.New(), Digest: "original", Status: "checked"}
	require.NoError(t, r.SavePreflight(ctx, &plan))
	for _, change := range []func(*resources.ResourceSubmission){
		func(p *resources.ResourceSubmission) { p.TeamID = uuid.New() },
		func(p *resources.ResourceSubmission) { p.ActorID = uuid.New() },
		func(p *resources.ResourceSubmission) { p.MembershipID = uuid.New() },
		func(p *resources.ResourceSubmission) { p.NamespaceUID = uuid.New() },
		func(p *resources.ResourceSubmission) { p.Revision = uuid.New() },
		func(p *resources.ResourceSubmission) { p.Digest = "modified" },
	} {
		other := plan
		change(&other)
		require.ErrorIs(t, r.ClaimPreflight(ctx, other), resources.ErrPlan)
	}
	require.NoError(t, r.ClaimPreflight(ctx, plan))
	require.ErrorIs(t, r.ClaimPreflight(ctx, plan), resources.ErrPlan)
	require.NoError(t, r.FinishCreation(ctx, plan.ID, "created", "[]"))
	require.ErrorIs(t, r.ClaimPreflight(ctx, plan), resources.ErrPlan)
	plan.ID, plan.CreatedAt = uuid.New(), time.Now().UTC().Add(-6*time.Minute)
	require.NoError(t, r.SavePreflight(ctx, &plan))
	require.ErrorIs(t, r.ClaimPreflight(ctx, plan), resources.ErrPlan)
}
