package persistence

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/gorm"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/team"
)

func TestInventoryLegacyPlatformTeamMariaDB(t *testing.T) {
	dsn := os.Getenv("ROCK_R5_TEST_DSN")
	if dsn == "" {
		t.Skip("requires disposable empty rock_r5 MariaDB schema 58")
	}
	db, err := gorm.Open(mysql.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { pool.Close() })
	var ready int
	require.NoError(t, db.Raw(`SELECT COUNT(*) FROM schema_migrations WHERE DATABASE()='rock_r5' AND version=58 AND dirty=0
		AND NOT EXISTS (SELECT 1 FROM users) AND NOT EXISTS (SELECT 1 FROM teams)`).Scan(&ready).Error)
	require.Equal(t, 1, ready, "use a fresh disposable rock_r5 database")
	now := time.Now().UTC().Truncate(time.Second)
	admin := seedUser(t, db, identity.UserStatusActive, "inventory@example.invalid")
	seedPlatformRole(t, db, admin.ID, team.PlatformRoleAdmin)
	// The offline cutover runs before the R5 columns exist.
	platform := seedTeam(t, db.Omit("Note", "DeletedAt"), "platform-inventory", team.TeamStatusActive)
	require.NoError(t, db.Model(&platform).Update("platform_marker", true).Error)
	m := seedMembership(t, db, admin.ID, platform.ID, team.RoleAdmin, team.MembershipStatusActive, now, nil)
	require.NoError(t, db.Model(&m).Update("source", "platform-role").Error)
	require.NoError(t, db.Model(&admin).Update("default_membership_id", m.ID).Error)
	require.NoError(t, db.Exec(`INSERT INTO team_project_quotas (team_id,total_limit,daily_limit,monthly_limit) VALUES (?,20,3,20)`, platform.ID).Error)
	repo := NewRepository(db)
	for range 2 {
		got, err := repo.InventoryLegacyPlatformTeam(t.Context(), now)
		require.NoError(t, err)
		require.Equal(t, 1, got.EffectivePlatformAdmins)
		require.Equal(t, uuid.MustParse(platform.ID), got.TeamID)
		require.Len(t, got.Memberships, 1)
		require.True(t, got.Memberships[0].PlatformAdmin && got.Memberships[0].Current)
		require.Equal(t, LegacySynthetic, got.Memberships[0].Origin)
		require.Equal(t, []LegacyPlatformDefault{{UserID: uuid.MustParse(admin.ID), MembershipID: uuid.MustParse(m.ID)}}, got.DefaultReferences)
		require.Equal(t, map[string]int64{"team_project_quotas": 1}, got.BusinessReferences)
		disposition, blockers := got.Review()
		require.Equal(t, PlatformTeamKeep, disposition)
		require.Empty(t, blockers)
	}
	var visible int64
	require.NoError(t, db.Table("teams").Where("platform_marker IS NULL").Count(&visible).Error)
	require.Zero(t, visible)
	report, err := repo.InventoryLegacyPlatformTeam(t.Context(), now)
	require.NoError(t, err)
	key, err := report.Confirmation()
	require.NoError(t, err)
	require.NotEmpty(t, key)
	require.NoError(t, repo.ApplyLegacyPlatformTeam(t.Context(), now, key))
	require.Error(t, repo.ApplyLegacyPlatformTeam(t.Context(), now, key))
	upgraded, err := repo.InventoryLegacyPlatformTeam(t.Context(), now)
	require.NoError(t, err)
	require.Equal(t, LegacyPlatformTeamInventory{EffectivePlatformAdmins: 1}, upgraded)
	var count int64
	require.NoError(t, db.Table("team_project_quotas").Where("team_id = ?", platform.ID).Count(&count).Error)
	require.Equal(t, int64(1), count)
	user, err := repo.FindUser(t.Context(), uuid.MustParse(admin.ID))
	require.NoError(t, err)
	require.Nil(t, user.DefaultMembershipID)
	require.NoError(t, db.Table("team_memberships").Where("user_id=? AND team_id=? AND status='active'", user.ID, report.TeamID).Count(&count).Error)
	require.Zero(t, count)
	require.NoError(t, db.Table("teams").Where("platform_marker IS NULL").Count(&visible).Error)
	require.Equal(t, int64(1), visible)
}

func TestLegacyPlatformTeamCutover(t *testing.T) {
	for _, scenario := range []string{"retire", "explicit", "stale", "blocked", "rollback"} {
		t.Run(scenario, func(t *testing.T) {
			db := newInventoryDB(t)
			ctx, now := t.Context(), time.Now().UTC()
			admin := seedUser(t, db, identity.UserStatusActive, "admin@example.invalid")
			seedPlatformRole(t, db, admin.ID, team.PlatformRoleAdmin)
			old := seedTeam(t, db, team.PlatformSlug, team.TeamStatusActive)
			require.NoError(t, db.Model(&old).Updates(map[string]any{"platform_marker": true, "name": team.PlatformName}).Error)
			member := seedMembership(t, db, admin.ID, old.ID, team.RoleAdmin, team.MembershipStatusActive, now, nil)
			require.NoError(t, db.Model(&member).Update("source", "bootstrap").Error)
			require.NoError(t, db.Model(&admin).Update("default_membership_id", member.ID).Error)
			repo := NewRepository(db)
			read := func() LegacyPlatformTeamInventory {
				state, err := repo.InventoryLegacyPlatformTeam(ctx, now)
				require.NoError(t, err)
				return state
			}
			var preserved membershipRow
			if scenario == "explicit" {
				user := seedUser(t, db, identity.UserStatusActive, "member@example.invalid")
				seedPlatformRole(t, db, user.ID, team.PlatformRoleAdmin)
				preserved = seedMembership(t, db, user.ID, old.ID, team.Roles(team.RoleDeveloper, team.RoleRelease), team.MembershipStatusActive, now, nil)
				require.NoError(t, db.Model(&preserved).Update("source", "control-plane-command").Error)
				require.NoError(t, db.Model(&user).Update("default_membership_id", preserved.ID).Error)
			}
			before := read()
			key, err := before.Confirmation()
			require.NoError(t, err)
			require.NotEmpty(t, key)
			switch scenario {
			case "blocked":
				require.NoError(t, db.Model(&member).Update("source", "unknown").Error)
			case "stale":
				require.NoError(t, db.Exec("INSERT INTO resource_log_access (team_id) VALUES (?)", old.ID).Error)
			case "rollback":
				require.NoError(t, db.Exec("CREATE TRIGGER reject_cutover BEFORE UPDATE ON teams BEGIN SELECT RAISE(ABORT,'failed'); END").Error)
			}
			current := read()
			err = repo.ApplyLegacyPlatformTeam(ctx, now, key)
			if scenario != "retire" && scenario != "explicit" {
				require.Error(t, err)
				require.Equal(t, current, read())
				return
			}
			require.NoError(t, err)
			require.Error(t, repo.ApplyLegacyPlatformTeam(ctx, now, key))
			updated, err := repo.FindUser(ctx, uuid.MustParse(admin.ID))
			require.NoError(t, err)
			require.Nil(t, updated.DefaultMembershipID)
			_, err = repo.FindEffectivePlatformAdmin(ctx, updated.ID, now)
			require.NoError(t, err)
			synthetic, err := repo.FindActiveOrAnyMembership(ctx, uuid.MustParse(member.ID))
			require.NoError(t, err)
			require.Equal(t, team.MembershipStatusRevoked, synthetic.Status)
			require.Equal(t, member.Version+1, synthetic.Version)
			teams, err := repo.ListAccountTeams(ctx)
			require.NoError(t, err)
			if scenario == "retire" {
				action, _ := read().Review()
				require.Equal(t, PlatformTeamRetired, action)
				require.Empty(t, teams)
				return
			}
			require.Len(t, teams, 1)
			require.Equal(t, before.TeamID, teams[0].ID)
			require.Equal(t, "原业务团队", teams[0].Name)
			user, err := repo.FindUser(ctx, uuid.MustParse(preserved.UserID))
			require.NoError(t, err)
			require.Equal(t, uuid.MustParse(preserved.ID), *user.DefaultMembershipID)
			memberContext, err := repo.FindEffectiveMembership(ctx, user.ID, before.TeamID, now)
			require.NoError(t, err)
			require.Equal(t, preserved.Role, string(memberContext.Membership.Role))
		})
	}
}

func newInventoryDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := newTestDB(t)
	// These tables are defined in SQL migrations, not the SQLite model set.
	for _, table := range []string{workflowDefinitions, "team_ci_secret_refs", "resource_log_access"} {
		require.NoError(t, db.Exec("CREATE TABLE IF NOT EXISTS "+table+" (team_id TEXT NOT NULL)").Error)
	}
	return db
}

func TestInventoryLegacyPlatformTeamAbsent(t *testing.T) {
	db := newInventoryDB(t)
	repo := NewRepository(db)
	ctx, now := context.Background(), time.Now().UTC()
	got, err := repo.InventoryLegacyPlatformTeam(ctx, now)
	require.NoError(t, err)
	require.Equal(t, LegacyPlatformTeamInventory{}, got)
	disposition, blockers := got.Review()
	require.Equal(t, PlatformTeamBlocked, disposition)
	require.Equal(t, []string{"no_effective_platform_admin"}, blockers)

	ordinary := seedTeam(t, db, team.PlatformSlug, team.TeamStatusActive)
	require.NoError(t, db.Model(&ordinary).Update("name", team.PlatformName).Error)
	admin := seedUser(t, db, identity.UserStatusActive, "admin@example.com")
	seedPlatformRole(t, db, admin.ID, team.PlatformRoleAdmin)
	seedPlatformRole(t, db, admin.ID, team.PlatformRoleAdmin)
	seedMembership(t, db, admin.ID, ordinary.ID, team.RoleAdmin, team.MembershipStatusActive, now, nil)
	got, err = repo.InventoryLegacyPlatformTeam(ctx, now)
	require.NoError(t, err)
	require.Equal(t, LegacyPlatformTeamInventory{EffectivePlatformAdmins: 1}, got)
	disposition, blockers = got.Review()
	require.Equal(t, PlatformTeamAbsent, disposition)
	require.Empty(t, blockers)
}

func TestInventoryLegacyPlatformTeamReadOnly(t *testing.T) {
	db := newInventoryDB(t)
	ctx, now := context.Background(), time.Now().UTC()
	platform := seedTeam(t, db, "platform-management-other", team.TeamStatusActive)
	require.NoError(t, db.Model(&platform).Update("platform_marker", true).Error)
	var want []LegacyPlatformMembership
	for _, source := range []string{"bootstrap", "platform-role"} {
		admin := seedUser(t, db, identity.UserStatusActive, source+"@example.com")
		seedPlatformRole(t, db, admin.ID, team.PlatformRoleAdmin)
		m := seedMembership(t, db, admin.ID, platform.ID, team.RoleAdmin, team.MembershipStatusActive, now, nil)
		require.NoError(t, db.Model(&m).Update("source", source).Error)
		require.NoError(t, db.Model(&admin).Update("default_membership_id", m.ID).Error)
		want = append(want, LegacyPlatformMembership{
			ID: uuid.MustParse(m.ID), UserID: uuid.MustParse(admin.ID), Role: team.RoleAdmin,
			Status: team.MembershipStatusActive, Current: true, PlatformAdmin: true, Origin: LegacySynthetic,
		})
	}

	// Keep SQLite's connection-local write guard in force for both scans.
	pool, err := db.DB()
	require.NoError(t, err)
	pool.SetMaxOpenConns(1)
	require.NoError(t, db.Exec("PRAGMA query_only = ON").Error)
	repo := NewRepository(db)
	got, err := repo.InventoryLegacyPlatformTeam(ctx, now)
	require.NoError(t, err)
	require.Equal(t, uuid.MustParse(platform.ID), got.TeamID)
	require.Equal(t, 2, got.EffectivePlatformAdmins)
	require.ElementsMatch(t, want, got.Memberships)
	require.Empty(t, got.BusinessReferences)
	disposition, blockers := got.Review()
	require.Equal(t, PlatformTeamRetire, disposition)
	require.Empty(t, blockers)
	require.ElementsMatch(t, []LegacyPlatformDefault{
		{UserID: want[0].UserID, MembershipID: want[0].ID},
		{UserID: want[1].UserID, MembershipID: want[1].ID},
	}, got.DefaultReferences)
	again, err := repo.InventoryLegacyPlatformTeam(ctx, now)
	require.NoError(t, err)
	require.Equal(t, got, again)
}

func TestInventoryLegacyPlatformTeamMixed(t *testing.T) {
	db := newInventoryDB(t)
	ctx, now := context.Background(), time.Now().UTC()
	platform := seedTeam(t, db, "legacy", team.TeamStatusActive)
	require.NoError(t, db.Model(&platform).Update("platform_marker", true).Error)
	other := seedTeam(t, db, team.PlatformSlug, team.TeamStatusActive)
	admin := seedUser(t, db, identity.UserStatusActive, "admin@example.com")
	seedPlatformRole(t, db, admin.ID, team.PlatformRoleAdmin)
	member := seedUser(t, db, identity.UserStatusActive, "member@example.com")
	roles := team.Roles(team.RoleDeveloper, team.RoleRelease)
	explicit := seedMembership(t, db, member.ID, platform.ID, roles, team.MembershipStatusActive, now, nil)
	require.NoError(t, db.Model(&explicit).Update("source", "control-plane-command").Error)
	self := seedMembership(t, db, admin.ID, platform.ID, team.RoleAdmin, team.MembershipStatusActive, now, nil)
	require.NoError(t, db.Model(&self).Update("source", "account-create").Error)
	history := seedMembership(t, db, member.ID, platform.ID, team.RoleViewer, team.MembershipStatusRevoked, now, nil)
	require.NoError(t, db.Model(&member).Update("default_membership_id", history.ID).Error)
	ordinary := seedMembership(t, db, admin.ID, other.ID, team.RoleAdmin, team.MembershipStatusActive, now, nil)
	require.NoError(t, db.Model(&admin).Update("default_membership_id", ordinary.ID).Error)

	for _, id := range []string{platform.ID, other.ID} {
		require.NoError(t, db.Create(&projectRow{
			ID: uuid.NewString(), TeamID: id, Slug: "private", Status: "active", RepositoryHash: make([]byte, 32),
		}).Error)
		for _, name := range []string{"dev", "prod"} {
			require.NoError(t, db.Create(&credential.DeliveryEnvironment{ID: uuid.NewString(), TeamID: id, Name: name}).Error)
		}
	}
	id := uuid.MustParse(platform.ID)
	require.NoError(t, db.Create(&namespaceGrant{Team: id, Namespace: "private", UID: uuid.New(), Revision: uuid.New()}).Error)
	op := testOperation(admin.ID, "legacy", now)
	op.TeamID = &id
	repo := NewRepository(db)
	require.NoError(t, repo.CreateOperation(ctx, op))

	got, err := repo.InventoryLegacyPlatformTeam(ctx, now)
	require.NoError(t, err)
	require.Equal(t, id, got.TeamID)
	require.Equal(t, 1, got.EffectivePlatformAdmins)
	require.ElementsMatch(t, []LegacyPlatformMembership{
		{ID: uuid.MustParse(explicit.ID), UserID: uuid.MustParse(member.ID), Role: roles, Status: team.MembershipStatusActive, Current: true, Origin: LegacyExplicit},
		{ID: uuid.MustParse(self.ID), UserID: uuid.MustParse(admin.ID), Role: team.RoleAdmin, Status: team.MembershipStatusActive, Current: true, PlatformAdmin: true, Origin: LegacyExplicit},
		{ID: uuid.MustParse(history.ID), UserID: uuid.MustParse(member.ID), Role: team.RoleViewer, Status: team.MembershipStatusRevoked, Origin: LegacyUnknown},
	}, got.Memberships)
	require.Equal(t, []LegacyPlatformDefault{{UserID: uuid.MustParse(member.ID), MembershipID: uuid.MustParse(history.ID)}}, got.DefaultReferences)
	require.Equal(t, map[string]int64{"projects": 1, "team_delivery_environments": 2, "namespace_grants": 1, "operations": 1}, got.BusinessReferences)
	disposition, blockers := got.Review()
	require.Equal(t, PlatformTeamBlocked, disposition)
	require.ElementsMatch(t, []string{"unknown_membership_origin:" + history.ID, "review_explicit_grant:" + explicit.ID}, blockers)
}

func TestInventoryLegacyPlatformTeamNoEffectiveAdmin(t *testing.T) {
	db := newInventoryDB(t)
	now := time.Now().UTC()
	platform := seedTeam(t, db, "legacy", team.TeamStatusActive)
	require.NoError(t, db.Model(&platform).Update("platform_marker", true).Error)
	disabled := seedUser(t, db, identity.UserStatusDisabled, "disabled@example.com")
	seedPlatformRole(t, db, disabled.ID, team.PlatformRoleAdmin)
	user := seedUser(t, db, identity.UserStatusActive, "former@example.com")
	seedPlatformRole(t, db, user.ID, team.PlatformRoleAuditor)
	expired := seedPlatformRole(t, db, user.ID, team.PlatformRoleAdmin)
	require.NoError(t, db.Model(&expired).Update("expires_at", now).Error)
	future := seedPlatformRole(t, db, user.ID, team.PlatformRoleAdmin)
	require.NoError(t, db.Model(&future).Update("effective_at", now.Add(time.Hour)).Error)
	revoked := seedPlatformRole(t, db, user.ID, team.PlatformRoleAdmin)
	require.NoError(t, db.Model(&revoked).Update("status", "revoked").Error)
	m := seedMembership(t, db, user.ID, platform.ID, team.RoleAdmin, team.MembershipStatusActive, now.Add(-time.Hour), &now)
	require.NoError(t, db.Model(&m).Update("source", "platform-role").Error)
	stale := seedMembership(t, db, disabled.ID, platform.ID, team.RoleAdmin, team.MembershipStatusActive, now, nil)
	require.NoError(t, db.Model(&stale).Update("source", "bootstrap").Error)
	// A corrupt cross-user preference must not disappear behind a membership owner join.
	require.NoError(t, db.Model(&disabled).Update("default_membership_id", m.ID).Error)

	got, err := NewRepository(db).InventoryLegacyPlatformTeam(context.Background(), now)
	require.NoError(t, err)
	require.Zero(t, got.EffectivePlatformAdmins)
	require.ElementsMatch(t, []LegacyPlatformMembership{
		{ID: uuid.MustParse(m.ID), UserID: uuid.MustParse(user.ID), Role: team.RoleAdmin, Status: team.MembershipStatusActive, Origin: LegacySynthetic},
		{ID: uuid.MustParse(stale.ID), UserID: uuid.MustParse(disabled.ID), Role: team.RoleAdmin, Status: team.MembershipStatusActive, Current: true, Origin: LegacySynthetic},
	}, got.Memberships)
	require.Equal(t, []LegacyPlatformDefault{{UserID: uuid.MustParse(disabled.ID), MembershipID: uuid.MustParse(m.ID)}}, got.DefaultReferences)
	disposition, blockers := got.Review()
	require.Equal(t, PlatformTeamBlocked, disposition)
	require.ElementsMatch(t, []string{"no_effective_platform_admin", "default_owner_mismatch:" + disabled.ID}, blockers)
}

func TestInventoryLegacyPlatformTeamDiscardsPartialScan(t *testing.T) {
	db := newInventoryDB(t)
	platform := seedTeam(t, db, "legacy", team.TeamStatusActive)
	require.NoError(t, db.Model(&platform).Update("platform_marker", true).Error)
	failure := errors.New("cannot count projects")
	require.NoError(t, db.Callback().Query().Before("gorm:query").Register("test:fail-project-count", func(tx *gorm.DB) {
		if tx.Statement.Table == "projects" {
			tx.AddError(failure)
		}
	}))
	got, err := NewRepository(db).InventoryLegacyPlatformTeam(context.Background(), time.Now().UTC())
	require.ErrorIs(t, err, failure)
	require.Equal(t, LegacyPlatformTeamInventory{}, got)
}
