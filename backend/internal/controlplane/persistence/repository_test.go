package persistence

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/outbox"
	"rock/internal/controlplane/team"
)

func TestOperationIdempotencyIsUniquePerActor(t *testing.T) {
	db := newTestDB(t)
	actor := seedUser(t, db, identity.UserStatusActive, "operation@example.com")
	repo := NewRepository(db)
	now := time.Now().UTC()
	first := testOperation(actor.ID, "same-key", now)
	require.NoError(t, repo.CreateOperation(context.Background(), first))
	require.Error(t, repo.CreateOperation(context.Background(), first))

	otherActor := seedUser(t, db, identity.UserStatusActive, "other-operation@example.com")
	second := testOperation(otherActor.ID, "same-key", now)
	require.NoError(t, repo.CreateOperation(context.Background(), second))

	got, err := repo.FindOperationByIdempotency(context.Background(), uuid.MustParse(actor.ID), "same-key")
	require.NoError(t, err)
	require.Equal(t, first.ID, got.ID)
}

func TestOutboxUniquenessAndForeignKeys(t *testing.T) {
	db := newTestDB(t)
	actor := seedUser(t, db, identity.UserStatusActive, "outbox@example.com")
	repo := NewRepository(db)
	now := time.Now().UTC()
	op := testOperation(actor.ID, "outbox-key", now)
	require.NoError(t, repo.CreateOperation(context.Background(), op))
	message := testOutbox(op.ID, now)
	require.NoError(t, repo.CreateOutbox(context.Background(), message))
	require.Error(t, repo.CreateOutbox(context.Background(), message))

	badOperation := message
	badOperation.ID = uuid.New()
	badOperation.OperationID = uuid.New()
	require.Error(t, repo.CreateOutbox(context.Background(), badOperation))
}

func TestPlatformTeamUpgrade(t *testing.T) {
	for _, scenario := range []string{"empty", "member", "namespace", "business", "policy-error"} {
		t.Run(scenario, func(t *testing.T) {
			db := newTestDB(t)
			ctx, now := context.Background(), time.Now().UTC()
			repo := NewRepository(db)
			admin := seedUser(t, db, identity.UserStatusActive, "admin@example.com")
			binding := seedPlatformRole(t, db, admin.ID, team.PlatformRoleAdmin)
			old := seedTeam(t, db, "default", team.TeamStatusActive)
			require.NoError(t, db.Model(&old).Update("name", "默认团队").Error)
			m := seedMembership(t, db, admin.ID, old.ID, team.RoleAdmin, team.MembershipStatusActive, now, nil)
			require.NoError(t, db.Model(&m).Update("source", "bootstrap").Error)
			if scenario == "member" {
				user := seedUser(t, db, identity.UserStatusActive, "user@example.com")
				seedMembership(t, db, user.ID, old.ID, team.RoleViewer, team.MembershipStatusActive, now, nil)
			}
			if scenario == "business" {
				op := testOperation(admin.ID, "legacy", now)
				id := uuid.MustParse(old.ID)
				op.TeamID = &id
				require.NoError(t, repo.CreateOperation(ctx, op))
			}
			policy := func(id uuid.UUID) ([]string, error) {
				require.Equal(t, old.ID, id.String())
				if scenario == "namespace" {
					return []string{"test"}, nil
				}
				if scenario == "policy-error" {
					return nil, fmt.Errorf("unavailable")
				}
				return nil, nil
			}
			for range 2 {
				require.NoError(t, repo.EnsurePlatformTeam(ctx, now, policy))
			}
			var platform teamRow
			require.NoError(t, db.Where("platform_marker=1").Take(&platform).Error)
			require.Equal(t, team.PlatformName, platform.Name)
			require.Equal(t, scenario == "empty", platform.ID == old.ID)
			business, err := repo.ListAccountTeams(ctx)
			require.NoError(t, err)
			if scenario == "empty" {
				require.Empty(t, business)
			} else {
				require.Len(t, business, 1)
				require.Equal(t, old.ID, business[0].ID.String())
				require.Equal(t, "原业务团队", business[0].Name)
			}
			uid, tid := uuid.MustParse(admin.ID), uuid.MustParse(platform.ID)
			_, err = repo.FindEffectiveMembership(ctx, uid, tid, now)
			require.NoError(t, err)
			require.NoError(t, db.Model(&binding).Update("status", "revoked").Error)
			_, err = repo.FindEffectiveMembership(ctx, uid, tid, now)
			require.ErrorIs(t, err, team.ErrAccessDenied)
		})
	}
}

func TestMembershipRevokeRequiresExpectedVersion(t *testing.T) {
	db := newTestDB(t)
	user := seedUser(t, db, identity.UserStatusActive, "revoke@example.com")
	target := seedTeam(t, db, "revoke", team.TeamStatusActive)
	membership := seedMembership(t, db, user.ID, target.ID, team.RoleAdmin, team.MembershipStatusActive, time.Now().Add(-time.Hour), nil)
	repo := NewRepository(db)

	_, err := repo.RevokeMembership(context.Background(), uuid.MustParse(membership.ID), 2, time.Now().UTC())
	require.Error(t, err)
	got, err := repo.FindActiveMembershipByID(context.Background(), uuid.MustParse(membership.ID))
	require.NoError(t, err)
	require.Equal(t, team.MembershipStatusActive, got.Status)

	_, err = repo.RevokeMembership(context.Background(), uuid.MustParse(membership.ID), 1, time.Now().UTC())
	require.ErrorIs(t, err, team.ErrLastMembership)
	other := seedTeam(t, db, "other", team.TeamStatusActive)
	seedMembership(t, db, user.ID, other.ID, team.RoleViewer, team.MembershipStatusActive, time.Now().Add(-time.Hour), nil)
	revoked, err := repo.RevokeMembership(context.Background(), uuid.MustParse(membership.ID), 1, time.Now().UTC())
	require.NoError(t, err)
	require.Equal(t, team.MembershipStatusRevoked, revoked.Status)
	require.Equal(t, 2, revoked.Version)
}

func TestCreateMembershipMapsActivePairUniquenessToStableError(t *testing.T) {
	db := newTestDB(t)
	user := seedUser(t, db, identity.UserStatusActive, "membership-duplicate@example.com")
	target := seedTeam(t, db, "membership-duplicate", team.TeamStatusActive)
	repo := NewRepository(db)
	now := time.Now().UTC()
	require.NoError(t, repo.CreateMembership(context.Background(), team.Membership{ID: uuid.New(), UserID: uuid.MustParse(user.ID), TeamID: uuid.MustParse(target.ID), Role: team.RoleViewer, Status: team.MembershipStatusActive, EffectiveAt: now, Source: "test", Version: 1, CreatedAt: now, UpdatedAt: now}))

	err := repo.CreateMembership(context.Background(), team.Membership{ID: uuid.New(), UserID: uuid.MustParse(user.ID), TeamID: uuid.MustParse(target.ID), Role: team.RoleAdmin, Status: team.MembershipStatusActive, EffectiveAt: now, Source: "test", Version: 1, CreatedAt: now, UpdatedAt: now})
	require.ErrorIs(t, err, ErrMembershipAlreadyActive)
}

func TestTeamSlugDuplicateClassifierRecognizesSQLiteAndMySQLMariaDBFormats(t *testing.T) {
	tests := []struct {
		name    string
		message string
		want    bool
	}{
		{name: "sqlite column", message: "UNIQUE constraint failed: teams.slug", want: true},
		{name: "sqlite unique index", message: "UNIQUE constraint failed: index 'uk_teams_slug'", want: true},
		{name: "mysql key", message: "Error 1062 (23000): Duplicate entry 'platform' for key 'uk_teams_slug'", want: true},
		{name: "mariadb qualified key", message: "Error 1062 (23000): Duplicate entry 'platform' for key 'controlplane.uk_teams_slug'", want: true},
		{name: "unrelated duplicate", message: "Error 1062 (23000): Duplicate entry 'user@example.com' for key 'uk_users_email'", want: false},
		{name: "unrelated sqlite unique", message: "UNIQUE constraint failed: users.email", want: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, isTeamSlugDuplicateError(errors.New(tt.message)))
		})
	}
}

func TestRunCommandUsesOperationTimestampForExpectedFailure(t *testing.T) {
	db := newTestDB(t)
	actor := seedUser(t, db, identity.UserStatusActive, "command-timestamp@example.com")
	repo := NewRepository(db)
	at := time.Date(2026, 8, 19, 12, 0, 0, 0, time.UTC)
	op := testOperation(actor.ID, "command-timestamp-key", at)

	got, err := repo.RunCommand(context.Background(), op, func(CommandStore) error { return nil }, func(CommandStore) error {
		return ExpectedFailure("EXPECTED", errors.New("expected"))
	})
	require.Error(t, err)
	require.Equal(t, at, got.UpdatedAt)
}

func TestUpdateOperationTargetsPersistsResolvedReferences(t *testing.T) {
	db := newTestDB(t)
	actor := seedUser(t, db, identity.UserStatusActive, "operation-targets@example.com")
	targetUser := seedUser(t, db, identity.UserStatusActive, "operation-target@example.com")
	targetTeam := seedTeam(t, db, "operation-target", team.TeamStatusActive)
	repo := NewRepository(db)
	at := time.Date(2026, 8, 19, 12, 0, 0, 0, time.UTC)
	op := testOperation(actor.ID, "operation-targets-key", at)
	op.Type = operation.TypeMembershipGrant
	require.NoError(t, repo.CreateOperation(context.Background(), op))

	teamID, userID := uuid.MustParse(targetTeam.ID), uuid.MustParse(targetUser.ID)
	require.NoError(t, repo.UpdateOperationTargets(context.Background(), op.ID, &teamID, &userID, at))
	got, err := repo.FindOperationByIdempotency(context.Background(), uuid.MustParse(actor.ID), op.IdempotencyKey)
	require.NoError(t, err)
	require.Equal(t, uuid.MustParse(targetTeam.ID), *got.TeamID)
	require.Equal(t, uuid.MustParse(targetUser.ID), *got.TargetUserID)
}

func TestOperationSchemaChecksAndForeignKeys(t *testing.T) {
	db := newTestDB(t)
	actor := seedUser(t, db, identity.UserStatusActive, "operation-fk@example.com")
	now := time.Now().UTC()
	valid := testOperation(actor.ID, "schema-key", now)
	require.Error(t, db.Create(&operationRow{ID: valid.ID.String(), Type: "invalid", Status: string(operation.StatusPending), ActorUserID: actor.ID, ScopeType: string(operation.ScopePlatform), RequestID: "request", IdempotencyKey: valid.IdempotencyKey, CommandHash: valid.CommandHash[:], CommandPayload: valid.CommandPayload, CreatedAt: now, UpdatedAt: now}).Error)
	require.Error(t, db.Create(&operationRow{ID: uuid.NewString(), Type: string(operation.TypeTeamCreate), Status: string(operation.StatusPending), ActorUserID: uuid.NewString(), ScopeType: string(operation.ScopePlatform), RequestID: "request", IdempotencyKey: "foreign-key", CommandHash: valid.CommandHash[:], CommandPayload: valid.CommandPayload, CreatedAt: now, UpdatedAt: now}).Error)
}

func TestTransactionCommitsBusinessOperationAndOutbox(t *testing.T) {
	db := newTestDB(t)
	actor := seedUser(t, db, identity.UserStatusActive, "commit@example.com")
	repo := NewRepository(db)
	now := time.Now().UTC()
	op := testOperation(actor.ID, "commit-key", now)
	teamRecord := team.Team{ID: uuid.New(), Slug: "committed", Name: "Committed", Status: team.TeamStatusActive, ConfigVersion: 1, CreatedAt: now, UpdatedAt: now}
	message := testOutbox(op.ID, now)

	_, err := repo.RunOperation(context.Background(), op, func(tx *Repository) error {
		require.NoError(t, tx.CreateTeam(context.Background(), teamRecord))
		message.AggregateID = teamRecord.ID
		require.NoError(t, tx.CreateOutbox(context.Background(), message))
		return tx.UpdateOperationStatus(context.Background(), op.ID, operation.StatusSucceeded, "", now)
	})
	require.NoError(t, err)

	var operationCount, outboxCount, teamCount int64
	db.Model(&operationRow{}).Count(&operationCount)
	db.Model(&outboxRow{}).Count(&outboxCount)
	db.Model(&teamRow{}).Where("id = ?", teamRecord.ID.String()).Count(&teamCount)
	require.Equal(t, int64(1), operationCount)
	require.Equal(t, int64(1), outboxCount)
	require.Equal(t, int64(1), teamCount)
}

func TestExpectedOperationFailureCommitsWithoutBusinessMutation(t *testing.T) {
	db := newTestDB(t)
	actor := seedUser(t, db, identity.UserStatusActive, "expected-failure@example.com")
	repo := NewRepository(db)
	now := time.Now().UTC()
	op := testOperation(actor.ID, "expected-failure-key", now)
	teamRecord := team.Team{ID: uuid.New(), Slug: "must-not-commit", Name: "Must Not Commit", Status: team.TeamStatusActive, ConfigVersion: 1, CreatedAt: now, UpdatedAt: now}

	_, err := repo.RunOperation(context.Background(), op, func(tx *Repository) error {
		if err := tx.CreateTeam(context.Background(), teamRecord); err != nil {
			return err
		}
		return ExpectedFailure("TEAM_EXISTS", errors.New("team already exists"))
	})
	require.Error(t, err)
	var failed operationRow
	require.NoError(t, db.First(&failed, "id = ?", op.ID.String()).Error)
	require.Equal(t, string(operation.StatusFailed), failed.Status)
	require.Equal(t, "TEAM_EXISTS", failed.ErrorCode)
	require.Equal(t, now, failed.UpdatedAt.UTC())
	var count int64
	db.Model(&teamRow{}).Where("id = ?", teamRecord.ID.String()).Count(&count)
	require.Zero(t, count)
}

func TestInfrastructureFailureRollsBackOperationAndBusinessMutation(t *testing.T) {
	db := newTestDB(t)
	actor := seedUser(t, db, identity.UserStatusActive, "rollback@example.com")
	repo := NewRepository(db)
	now := time.Now().UTC()
	op := testOperation(actor.ID, "rollback-key", now)
	teamRecord := team.Team{ID: uuid.New(), Slug: "rolled-back", Name: "Rolled Back", Status: team.TeamStatusActive, ConfigVersion: 1, CreatedAt: now, UpdatedAt: now}

	_, err := repo.RunOperation(context.Background(), op, func(tx *Repository) error {
		require.NoError(t, tx.CreateTeam(context.Background(), teamRecord))
		return errors.New("database unavailable")
	})
	require.EqualError(t, err, "database unavailable")
	var count int64
	db.Model(&operationRow{}).Where("id = ?", op.ID.String()).Count(&count)
	require.Zero(t, count)
	db.Model(&teamRow{}).Where("id = ?", teamRecord.ID.String()).Count(&count)
	require.Zero(t, count)
}

func TestRepositoryListsOnlyEffectiveTeamsInSlugOrder(t *testing.T) {
	db := newTestDB(t)
	repo := NewRepository(db)
	now := time.Date(2026, 8, 17, 12, 0, 0, 0, time.UTC)
	user := seedUser(t, db, identity.UserStatusActive, "user@example.com")
	zeta := seedTeam(t, db, "zeta", team.TeamStatusActive)
	alpha := seedTeam(t, db, "alpha", team.TeamStatusActive)
	suspended := seedTeam(t, db, "hidden", team.TeamStatusSuspended)
	seedMembership(t, db, user.ID, zeta.ID, team.RoleDeveloper, team.MembershipStatusActive, now.Add(-time.Hour), nil)
	seedMembership(t, db, user.ID, alpha.ID, team.RoleViewer, team.MembershipStatusActive, now.Add(-time.Hour), nil)
	seedMembership(t, db, user.ID, suspended.ID, team.RoleAdmin, team.MembershipStatusActive, now.Add(-time.Hour), nil)

	got, err := repo.ListEffectiveMemberships(context.Background(), uuid.MustParse(user.ID), now)
	require.NoError(t, err)
	require.Len(t, got, 2)
	require.Equal(t, []string{"alpha", "zeta"}, []string{got[0].Team.Slug, got[1].Team.Slug})
	require.Equal(t, []team.Role{team.RoleViewer, team.RoleDeveloper}, []team.Role{got[0].Membership.Role, got[1].Membership.Role})
}

func TestRepositoryFiltersMembershipTimeWindow(t *testing.T) {
	db := newTestDB(t)
	repo := NewRepository(db)
	now := time.Date(2026, 8, 17, 12, 0, 0, 0, time.UTC)
	user := seedUser(t, db, identity.UserStatusActive, "time@example.com")
	future := seedTeam(t, db, "future", team.TeamStatusActive)
	expired := seedTeam(t, db, "expired", team.TeamStatusActive)
	seedMembership(t, db, user.ID, future.ID, team.RoleViewer, team.MembershipStatusActive, now.Add(time.Minute), nil)
	seedMembership(t, db, user.ID, expired.ID, team.RoleViewer, team.MembershipStatusActive, now.Add(-time.Hour), timePointer(now))

	got, err := repo.ListEffectiveMemberships(context.Background(), uuid.MustParse(user.ID), now)
	require.NoError(t, err)
	require.Empty(t, got)
}

func TestRepositoryFindEffectiveMembership(t *testing.T) {
	db := newTestDB(t)
	repo := NewRepository(db)
	now := time.Date(2026, 8, 17, 12, 0, 0, 0, time.UTC)
	user := seedUser(t, db, identity.UserStatusActive, "member@example.com")
	target := seedTeam(t, db, "target", team.TeamStatusActive)
	seedMembership(t, db, user.ID, target.ID, team.RoleAdmin, team.MembershipStatusActive, now, nil)

	got, err := repo.FindEffectiveMembership(context.Background(), uuid.MustParse(user.ID), uuid.MustParse(target.ID), now)
	require.NoError(t, err)
	require.Equal(t, team.RoleAdmin, got.Membership.Role)
	require.Equal(t, "target", got.Team.Slug)
}

func TestRepositoryDoesNotSynthesizeTeamAccessFromPlatformRole(t *testing.T) {
	db := newTestDB(t)
	repo := NewRepository(db)
	user := seedUser(t, db, identity.UserStatusActive, "platform@example.com")
	target := seedTeam(t, db, "target", team.TeamStatusActive)
	seedPlatformRole(t, db, user.ID, team.PlatformRoleAdmin)

	_, err := repo.FindEffectiveMembership(context.Background(), uuid.MustParse(user.ID), uuid.MustParse(target.ID), time.Now().UTC())
	require.ErrorIs(t, err, team.ErrAccessDenied)
}

func TestRepositoryFindUser(t *testing.T) {
	db := newTestDB(t)
	repo := NewRepository(db)
	row := seedUser(t, db, identity.UserStatusActive, "USER@example.com")

	got, err := repo.FindUser(context.Background(), uuid.MustParse(row.ID))
	require.NoError(t, err)
	require.Equal(t, "user@example.com", got.Email)
	require.True(t, got.IsActive())

	_, err = repo.FindUser(context.Background(), uuid.New())
	require.ErrorIs(t, err, identity.ErrUserNotFound)
}

func TestSchemaEnforcesUniqueEmailAndSlug(t *testing.T) {
	db := newTestDB(t)
	seedUser(t, db, identity.UserStatusActive, "unique@example.com")
	require.Error(t, db.Create(&userRow{ID: uuid.NewString(), Email: "unique@example.com", Status: string(identity.UserStatusActive), ProfileVersion: 1}).Error)
	seedTeam(t, db, "unique", team.TeamStatusActive)
	require.Error(t, db.Create(&teamRow{ID: uuid.NewString(), Slug: "unique", Name: "Duplicate", Status: string(team.TeamStatusActive), ConfigVersion: 1}).Error)
}

func TestSchemaEnforcesMembershipForeignKeys(t *testing.T) {
	db := newTestDB(t)
	err := db.Create(&membershipRow{
		ID: uuid.NewString(), UserID: uuid.NewString(), TeamID: uuid.NewString(), Role: string(team.RoleViewer),
		Status: string(team.MembershipStatusActive), EffectiveAt: time.Now().UTC(), Source: "test", Version: 1,
	}).Error
	require.Error(t, err)
}

func TestSchemaAllowsOnlyOneActiveMembershipPerUserTeam(t *testing.T) {
	db := newTestDB(t)
	user := seedUser(t, db, identity.UserStatusActive, "active@example.com")
	target := seedTeam(t, db, "active", team.TeamStatusActive)
	seedMembership(t, db, user.ID, target.ID, team.RoleViewer, team.MembershipStatusActive, time.Now().Add(-time.Hour), nil)

	err := db.Create(&membershipRow{
		ID: uuid.NewString(), UserID: user.ID, TeamID: target.ID, Role: string(team.RoleAdmin),
		Status: string(team.MembershipStatusActive), EffectiveAt: time.Now().UTC(), Source: "test", Version: 1,
	}).Error
	require.Error(t, err)

	require.NoError(t, db.Create(&membershipRow{
		ID: uuid.NewString(), UserID: user.ID, TeamID: target.ID, Role: string(team.RoleViewer),
		Status: string(team.MembershipStatusRevoked), EffectiveAt: time.Now().UTC(), Source: "history", Version: 1,
	}).Error)
}

func newTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared&_foreign_keys=on", uuid.NewString())
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, AutoMigrateForTest(db))
	return db
}

func testOperation(actorID, key string, now time.Time) operation.Operation {
	return operation.Operation{ID: uuid.New(), Type: operation.TypeTeamCreate, Status: operation.StatusPending, ActorUserID: uuid.MustParse(actorID), ScopeType: operation.ScopePlatform, RequestID: "request-1", IdempotencyKey: key, CommandHash: [32]byte{1}, CommandPayload: []byte(`{"slug":"team"}`), CreatedAt: now, UpdatedAt: now}
}

func testOutbox(operationID uuid.UUID, now time.Time) outbox.Message {
	return outbox.Message{ID: uuid.New(), OperationID: operationID, EventType: outbox.EventTeamCreated, AggregateType: outbox.AggregateTypeTeam, AggregateID: uuid.New(), Payload: []byte(`{"id":"team"}`), Status: outbox.StatusPending, AvailableAt: now, CreatedAt: now, UpdatedAt: now}
}

func seedUser(t *testing.T, db *gorm.DB, status identity.UserStatus, email string) userRow {
	t.Helper()
	row := userRow{ID: uuid.NewString(), Email: normalizeEmail(email), DisplayName: "User", Status: string(status), ProfileVersion: 1}
	require.NoError(t, db.Create(&row).Error)
	return row
}

func seedTeam(t *testing.T, db *gorm.DB, slug string, status team.TeamStatus) teamRow {
	t.Helper()
	row := teamRow{ID: uuid.NewString(), Slug: slug, Name: slug, Status: string(status), ConfigVersion: 1}
	require.NoError(t, db.Create(&row).Error)
	return row
}

func seedMembership(t *testing.T, db *gorm.DB, userID, teamID string, role team.Role, status team.MembershipStatus, effectiveAt time.Time, expiresAt *time.Time) membershipRow {
	t.Helper()
	row := membershipRow{ID: uuid.NewString(), UserID: userID, TeamID: teamID, Role: string(role), Status: string(status), EffectiveAt: effectiveAt, ExpiresAt: expiresAt, Source: "test", Version: 1}
	require.NoError(t, db.Create(&row).Error)
	return row
}

func seedPlatformRole(t *testing.T, db *gorm.DB, userID string, role team.PlatformRole) platformRoleBindingRow {
	t.Helper()
	row := platformRoleBindingRow{ID: uuid.NewString(), UserID: userID, Role: string(role), Scope: string(team.PlatformScopePlatform), EffectiveAt: time.Now().Add(-time.Hour), GrantReference: "bootstrap", Status: string(team.BindingStatusActive), Version: 1}
	require.NoError(t, db.Create(&row).Error)
	return row
}

func timePointer(value time.Time) *time.Time { return &value }
