package command

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/team"
)

func TestRepositoryBackedCreateTeamConcurrentReplayAndConflict(t *testing.T) {
	now := time.Date(2026, 8, 19, 12, 0, 0, 0, time.UTC)
	db, repo := newConcurrentCommandDB(t)
	actorID := seedCommandUser(t, db, "actor@example.com")
	service := NewService(repo, allowAuthorizer{}, fixedClock{now})
	actor := platformActor(actorID, "request-concurrent")

	start := make(chan struct{})
	results := make(chan commandResult, 2)
	var ready sync.WaitGroup
	ready.Add(2)
	for range 2 {
		go func() {
			ready.Done()
			<-start
			op, err := service.CreateTeam(context.Background(), actor, "concurrent-key", CreateTeam{Slug: "concurrent", Name: "Concurrent"})
			results <- commandResult{operation: op, err: err}
		}()
	}
	ready.Wait()
	close(start)
	first, second := <-results, <-results
	require.NoError(t, first.err)
	require.NoError(t, second.err)
	require.Equal(t, first.operation.ID, second.operation.ID)
	require.Equal(t, int64(1), commandTableCount(t, db, "operations"))
	require.Equal(t, int64(1), commandTableCount(t, db, "teams"))
	require.Equal(t, int64(1), commandTableCount(t, db, "outbox_messages"))
	var aggregateID, payload string
	require.NoError(t, db.Table("teams").Select("id").Scan(&aggregateID).Error)
	require.NoError(t, db.Table("outbox_messages").Select("payload").Scan(&payload).Error)
	require.Equal(t, `{"aggregate_id":"`+aggregateID+`"}`, payload)

	_, err := service.CreateTeam(context.Background(), actor, "concurrent-key", CreateTeam{Slug: "other", Name: "Other"})
	require.ErrorIs(t, err, ErrIdempotencyConflict)
}

func TestRepositoryBackedCreateTeamDuplicateSlugPersistsExpectedFailureWithoutOutbox(t *testing.T) {
	now := time.Date(2026, 8, 19, 12, 0, 0, 0, time.UTC)
	db, repo := newCommandDB(t)
	actorID := seedCommandUser(t, db, "duplicate-slug@example.com")
	service := NewService(repo, allowAuthorizer{}, fixedClock{now})
	actor := platformActor(actorID, "request-duplicate-slug")

	_, err := service.CreateTeam(context.Background(), actor, "duplicate-first", CreateTeam{Slug: "duplicate", Name: "First"})
	require.NoError(t, err)
	failed, err := service.CreateTeam(context.Background(), actor, "duplicate-second", CreateTeam{Slug: "duplicate", Name: "Second"})

	require.ErrorIs(t, err, ErrTeamSlugAlreadyExists)
	require.Equal(t, operation.StatusFailed, failed.Status)
	require.Equal(t, CodeTeamSlugAlreadyExists, failed.ErrorCode)
	require.Equal(t, int64(1), commandTableCount(t, db, "teams"))
	require.Equal(t, int64(2), commandTableCount(t, db, "operations"))
	require.Equal(t, int64(1), commandTableCount(t, db, "outbox_messages"))
}

func TestRepositoryBackedConcurrentDifferentPayloadsReturnOneConflict(t *testing.T) {
	now := time.Date(2026, 8, 19, 12, 0, 0, 0, time.UTC)
	db, repo := newConcurrentCommandDB(t)
	actorID := seedCommandUser(t, db, "actor@example.com")
	service := NewService(repo, allowAuthorizer{}, fixedClock{now})
	actor := platformActor(actorID, "request-concurrent-conflict")

	start := make(chan struct{})
	results := make(chan commandResult, 2)
	var ready sync.WaitGroup
	ready.Add(2)
	for _, command := range []CreateTeam{{Slug: "first", Name: "First"}, {Slug: "second", Name: "Second"}} {
		go func(command CreateTeam) {
			ready.Done()
			<-start
			op, err := service.CreateTeam(context.Background(), actor, "conflicting-key", command)
			results <- commandResult{operation: op, err: err}
		}(command)
	}
	ready.Wait()
	close(start)
	first, second := <-results, <-results

	var succeeded, conflicted int
	for _, result := range []commandResult{first, second} {
		if result.err == nil {
			succeeded++
			continue
		}
		require.ErrorIs(t, result.err, ErrIdempotencyConflict)
		conflicted++
	}
	require.Equal(t, 1, succeeded)
	require.Equal(t, 1, conflicted)
	require.Equal(t, int64(1), commandTableCount(t, db, "operations"))
	require.Equal(t, int64(1), commandTableCount(t, db, "teams"))
	require.Equal(t, int64(1), commandTableCount(t, db, "outbox_messages"))
}

func TestRepositoryBackedGrantToUnknownTeamCommitsFailedOperationWithoutForeignKey(t *testing.T) {
	now := time.Date(2026, 8, 19, 12, 0, 0, 0, time.UTC)
	db, repo := newCommandDB(t)
	actorID := seedCommandUser(t, db, "actor@example.com")
	targetID := seedCommandUser(t, db, "target@example.com")
	service := NewService(repo, allowAuthorizer{}, fixedClock{now})
	missingTeamID := uuid.New()

	got, err := service.GrantMembership(context.Background(), platformActor(actorID, "request-missing-team"), "missing-team", GrantMembership{TeamID: missingTeamID, UserID: targetID, Role: team.RoleViewer})
	require.ErrorIs(t, err, ErrTeamNotFound)
	require.Equal(t, operation.StatusFailed, got.Status)
	require.Equal(t, CodeTeamNotFound, got.ErrorCode)
	require.Nil(t, got.TeamID)
	require.Equal(t, &targetID, got.TargetUserID)
	require.Equal(t, now, got.UpdatedAt)
	require.Contains(t, string(got.CommandPayload), missingTeamID.String())
	require.Equal(t, int64(1), commandTableCount(t, db, "operations"))
	require.Equal(t, int64(0), commandTableCount(t, db, "team_memberships"))
	require.Equal(t, int64(0), commandTableCount(t, db, "outbox_messages"))
}

func TestRepositoryBackedGrantToInactiveTeamPersistsResolvedUserWithoutTeamReference(t *testing.T) {
	now := time.Date(2026, 8, 19, 12, 0, 0, 0, time.UTC)
	db, repo := newCommandDB(t)
	actorID := seedCommandUser(t, db, "actor@example.com")
	targetID := seedCommandUser(t, db, "target@example.com")
	teamID := seedCommandTeam(t, db, "inactive-target")
	require.NoError(t, db.Model(&team.Team{}).Where("id = ?", teamID.String()).Update("status", team.TeamStatusSuspended).Error)
	service := NewService(repo, allowAuthorizer{}, fixedClock{now})

	got, err := service.GrantMembership(context.Background(), platformActor(actorID, "request-inactive-team"), "inactive-team", GrantMembership{TeamID: teamID, UserID: targetID, Role: team.RoleViewer})
	require.ErrorIs(t, err, ErrTeamNotFound)
	require.Equal(t, operation.StatusFailed, got.Status)
	require.Equal(t, CodeTeamNotFound, got.ErrorCode)
	require.Nil(t, got.TeamID)
	require.Equal(t, &targetID, got.TargetUserID)
	require.Contains(t, string(got.CommandPayload), teamID.String())
	require.Equal(t, int64(1), commandTableCount(t, db, "operations"))
	require.Equal(t, int64(0), commandTableCount(t, db, "team_memberships"))
	require.Equal(t, int64(0), commandTableCount(t, db, "outbox_messages"))
}

func TestRepositoryBackedGrantToUnknownUserCommitsFailedOperationWithoutForeignKey(t *testing.T) {
	now := time.Date(2026, 8, 19, 12, 0, 0, 0, time.UTC)
	db, repo := newCommandDB(t)
	actorID := seedCommandUser(t, db, "actor@example.com")
	teamID := seedCommandTeam(t, db, "target")
	service := NewService(repo, allowAuthorizer{}, fixedClock{now})
	missingUserID := uuid.New()

	got, err := service.GrantMembership(context.Background(), platformActor(actorID, "request-missing-user"), "missing-user", GrantMembership{TeamID: teamID, UserID: missingUserID, Role: team.RoleViewer})
	require.ErrorIs(t, err, identity.ErrUserNotFound)
	require.Equal(t, operation.StatusFailed, got.Status)
	require.Equal(t, CodeUserNotFound, got.ErrorCode)
	require.Equal(t, &teamID, got.TeamID)
	require.Nil(t, got.TargetUserID)
	require.Contains(t, string(got.CommandPayload), missingUserID.String())
	require.Equal(t, int64(1), commandTableCount(t, db, "operations"))
	require.Equal(t, int64(0), commandTableCount(t, db, "team_memberships"))
	require.Equal(t, int64(0), commandTableCount(t, db, "outbox_messages"))
}

func TestRepositoryBackedMembershipTargetsResolveInsideTransaction(t *testing.T) {
	now := time.Date(2026, 8, 19, 12, 0, 0, 0, time.UTC)
	db, repo := newCommandDB(t)
	actorID := seedCommandUser(t, db, "actor@example.com")
	targetID := seedCommandUser(t, db, "target@example.com")
	teamID := seedCommandTeam(t, db, "target")
	service := NewService(transactionOnlyStore{repo: repo}, allowAuthorizer{}, fixedClock{now})
	actor := platformActor(actorID, "request-transaction-targets")

	granted, err := service.GrantMembership(context.Background(), actor, "transaction-grant", GrantMembership{TeamID: teamID, UserID: targetID, Role: team.RoleViewer})
	require.NoError(t, err)
	require.Equal(t, operation.StatusSucceeded, granted.Status)
	require.Equal(t, &teamID, granted.TeamID)
	require.Equal(t, &targetID, granted.TargetUserID)

	var membershipID string
	require.NoError(t, db.Table("team_memberships").Select("id").Scan(&membershipID).Error)
	seedOtherMembership(t, db, repo, targetID, now)
	revoked, err := service.RevokeMembership(context.Background(), actor, "transaction-revoke", RevokeMembership{TeamID: teamID, MembershipID: uuid.MustParse(membershipID), ExpectedVersion: 1})
	require.NoError(t, err)
	require.Equal(t, operation.StatusSucceeded, revoked.Status)
	require.Equal(t, &teamID, revoked.TeamID)
	require.Equal(t, &targetID, revoked.TargetUserID)
}

func TestRepositoryBackedGrantRejectsExpiryAtResolvedEffectiveAt(t *testing.T) {
	now := time.Date(2026, 8, 19, 12, 0, 0, 0, time.UTC)
	db, repo := newCommandDB(t)
	actorID, targetID, teamID := seedCommandUser(t, db, "actor@example.com"), seedCommandUser(t, db, "target@example.com"), seedCommandTeam(t, db, "target")
	service := NewService(repo, allowAuthorizer{}, fixedClock{now})
	expiresAt := now

	_, err := service.GrantMembership(context.Background(), platformActor(actorID, "request-expiry"), "expiry-key", GrantMembership{TeamID: teamID, UserID: targetID, Role: team.RoleViewer, ExpiresAt: &expiresAt})
	require.ErrorIs(t, err, ErrInvalidCommand)
	require.Equal(t, int64(0), commandTableCount(t, db, "operations"))
}

func seedOtherMembership(t *testing.T, db *gorm.DB, repo *persistence.Repository, user uuid.UUID, now time.Time) {
	t.Helper()
	require.NoError(t, repo.CreateMembership(context.Background(), team.Membership{ID: uuid.New(), TeamID: seedCommandTeam(t, db, "other"), UserID: user, Role: team.RoleViewer, Status: team.MembershipStatusActive, EffectiveAt: now, Source: "test", Version: 1, CreatedAt: now, UpdatedAt: now}))
}

func TestRepositoryBackedRevokePreservesHistoryAndWritesCanonicalEvent(t *testing.T) {
	now := time.Date(2026, 8, 19, 12, 0, 0, 0, time.UTC)
	db, repo := newCommandDB(t)
	actorID, targetID, teamID := seedCommandUser(t, db, "actor@example.com"), seedCommandUser(t, db, "target@example.com"), seedCommandTeam(t, db, "target")
	membershipID := uuid.New()
	require.NoError(t, db.Exec("INSERT INTO team_memberships (id, team_id, user_id, role, status, effective_at, source, version, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)", membershipID.String(), teamID.String(), targetID.String(), string(team.RoleViewer), string(team.MembershipStatusActive), now.Add(-time.Hour), "test", 1, now, now).Error)
	service := NewService(repo, allowAuthorizer{}, fixedClock{now})

	seedOtherMembership(t, db, repo, targetID, now)
	got, err := service.RevokeMembership(context.Background(), platformActor(actorID, "request-revoke"), "revoke-key", RevokeMembership{TeamID: teamID, MembershipID: membershipID, ExpectedVersion: 1})
	require.NoError(t, err)
	require.Equal(t, operation.StatusSucceeded, got.Status)
	var status string
	var version int
	var payload string
	require.NoError(t, db.Table("team_memberships").Select("status, version").Where("id = ?", membershipID.String()).Row().Scan(&status, &version))
	require.Equal(t, string(team.MembershipStatusRevoked), status)
	require.Equal(t, 2, version)
	require.NoError(t, db.Table("outbox_messages").Select("payload").Scan(&payload).Error)
	require.Equal(t, `{"aggregate_id":"`+membershipID.String()+`"}`, payload)
}

func TestRepositoryBackedGrantResolvesOmittedEffectiveAtBeforeExpiryAndHashesOriginalPayload(t *testing.T) {
	now := time.Date(2026, 8, 19, 12, 0, 0, 0, time.UTC)
	db, repo := newCommandDB(t)
	actorID, targetID, teamID := seedCommandUser(t, db, "actor@example.com"), seedCommandUser(t, db, "target@example.com"), seedCommandTeam(t, db, "target")
	service := NewService(repo, allowAuthorizer{}, fixedClock{now})
	expiresAt := now.Add(time.Hour)
	command := GrantMembership{TeamID: teamID, UserID: targetID, Role: team.RoleDeveloper, ExpiresAt: &expiresAt}

	first, err := service.GrantMembership(context.Background(), platformActor(actorID, "request-effective"), "effective-key", command)
	require.NoError(t, err)
	replayService := NewService(repo, allowAuthorizer{}, fixedClock{now.Add(time.Hour)})
	replay, err := replayService.GrantMembership(context.Background(), platformActor(actorID, "request-effective"), "effective-key", command)
	require.NoError(t, err)
	require.Equal(t, first.ID, replay.ID)

	var effectiveAt time.Time
	require.NoError(t, db.Table("team_memberships").Select("effective_at").Scan(&effectiveAt).Error)
	require.Equal(t, now, effectiveAt.UTC())
}

func TestRepositoryBackedConcurrentGrantsPersistMembershipAlreadyActiveFailure(t *testing.T) {
	now := time.Date(2026, 8, 19, 12, 0, 0, 0, time.UTC)
	db, repo := newConcurrentCommandDB(t)
	actorID, targetID, teamID := seedCommandUser(t, db, "actor@example.com"), seedCommandUser(t, db, "target@example.com"), seedCommandTeam(t, db, "target")
	service := NewService(repo, allowAuthorizer{}, fixedClock{now})
	actor := platformActor(actorID, "request-concurrent-grant")

	start := make(chan struct{})
	results := make(chan commandResult, 2)
	var ready sync.WaitGroup
	ready.Add(2)
	for _, key := range []string{"grant-one", "grant-two"} {
		go func(key string) {
			ready.Done()
			<-start
			op, err := service.GrantMembership(context.Background(), actor, key, GrantMembership{TeamID: teamID, UserID: targetID, Role: team.RoleViewer})
			results <- commandResult{operation: op, err: err}
		}(key)
	}
	ready.Wait()
	close(start)
	first, second := <-results, <-results
	resultsByError := []commandResult{first, second}
	var succeeded, failed int
	for _, result := range resultsByError {
		if result.err == nil {
			succeeded++
			continue
		}
		require.ErrorIs(t, result.err, ErrMembershipAlreadyActive)
		require.Equal(t, operation.StatusFailed, result.operation.Status)
		require.Equal(t, CodeMembershipAlreadyActive, result.operation.ErrorCode)
		failed++
	}
	require.Equal(t, 1, succeeded)
	require.Equal(t, 1, failed)
	require.Equal(t, int64(1), commandTableCount(t, db, "team_memberships"))
	require.Equal(t, int64(2), commandTableCount(t, db, "operations"))
	require.Equal(t, int64(1), commandTableCount(t, db, "outbox_messages"))
}

type commandResult struct {
	operation operation.Operation
	err       error
}

type transactionOnlyStore struct{ repo *persistence.Repository }

func (s transactionOnlyStore) RunCommand(ctx context.Context, op operation.Operation, prepare, fn func(persistence.CommandStore) error) (operation.Operation, error) {
	if op.Type == operation.TypeMembershipGrant || op.Type == operation.TypeMembershipRevoke {
		if op.TeamID != nil || op.TargetUserID != nil {
			return operation.Operation{}, fmt.Errorf("membership targets must resolve inside the command transaction")
		}
	}
	return s.repo.RunCommand(ctx, op, prepare, fn)
}

func (transactionOnlyStore) FindActiveOrAnyMembership(context.Context, uuid.UUID) (team.Membership, error) {
	return team.Membership{}, fmt.Errorf("membership must not resolve before the command transaction")
}

func (transactionOnlyStore) FindUser(context.Context, uuid.UUID) (identity.User, error) {
	return identity.User{}, fmt.Errorf("user must not resolve before the command transaction")
}

func (transactionOnlyStore) FindTeam(context.Context, uuid.UUID) (team.Team, error) {
	return team.Team{}, fmt.Errorf("team must not resolve before the command transaction")
}

func newCommandDB(t *testing.T) (*gorm.DB, *persistence.Repository) {
	t.Helper()
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared&_foreign_keys=on&_busy_timeout=5000", uuid.NewString())
	return openCommandDB(t, dsn)
}

func newConcurrentCommandDB(t *testing.T) (*gorm.DB, *persistence.Repository) {
	t.Helper()
	// Shared-cache table locks bypass SQLite's busy timeout. WAL lets independent
	// connections read committed operations while another command writes.
	return openCommandDB(t, filepath.Join(t.TempDir(), "commands.db")+"?_journal_mode=WAL&_foreign_keys=on&_busy_timeout=5000")
}

func openCommandDB(t *testing.T, dsn string) (*gorm.DB, *persistence.Repository) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, pool.Close()) })
	require.NoError(t, persistence.AutoMigrateForTest(db))
	return db, persistence.NewRepository(db)
}

func seedCommandUser(t *testing.T, db *gorm.DB, email string) uuid.UUID {
	t.Helper()
	id := uuid.New()
	require.NoError(t, db.Exec("INSERT INTO users (id, email, display_name, resource_username, status, profile_version, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)", id.String(), email, "User", identity.ResourceUsernameForID(id), string(identity.UserStatusActive), 1, time.Now().UTC(), time.Now().UTC()).Error)
	return id
}

func seedCommandTeam(t *testing.T, db *gorm.DB, slug string) uuid.UUID {
	t.Helper()
	id := uuid.New()
	require.NoError(t, db.Exec("INSERT INTO teams (id, slug, name, status, config_version, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)", id.String(), slug, "Team", string(team.TeamStatusActive), 1, time.Now().UTC(), time.Now().UTC()).Error)
	return id
}

func commandTableCount(t *testing.T, db *gorm.DB, table string) int64 {
	t.Helper()
	var count int64
	require.NoError(t, db.Table(table).Count(&count).Error)
	return count
}
