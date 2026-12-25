package command

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"rock/internal/controlplane/authorization"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/outbox"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/scope"
	"rock/internal/controlplane/team"
)

func TestCreateTeamCommitsSucceededOperationAndOutbox(t *testing.T) {
	now := time.Date(2026, 8, 19, 12, 0, 0, 0, time.UTC)
	actor := platformActor(uuid.New(), "request-create")
	store := newMemoryStore()
	service := NewService(store, allowAuthorizer{}, fixedClock{now})

	got, err := service.CreateTeam(context.Background(), actor, "create-team", CreateTeam{Slug: " Platform ", Name: " Platform-Team "})
	require.NoError(t, err)
	require.Equal(t, operation.StatusSucceeded, got.Status)
	require.Len(t, store.teams, 1)
	require.Len(t, store.outbox, 1)
	require.Equal(t, outbox.EventTeamCreated, store.outbox[0].EventType)
	require.Equal(t, store.outbox[0].OperationID, got.ID)
	require.Equal(t, "platform", onlyTeam(t, store).Slug)
	require.Equal(t, 1, onlyTeam(t, store).ConfigVersion)
}

func TestGrantMembershipAllowsMatchingTeamAdmin(t *testing.T) {
	now := time.Date(2026, 8, 19, 12, 0, 0, 0, time.UTC)
	actorID, teamID, adminMembershipID, targetID := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	actor := teamActor(actorID, teamID, adminMembershipID, "request-grant")
	store := newMemoryStore()
	store.teams[teamID] = activeTeam(teamID, now)
	store.users[targetID] = activeUser(targetID)
	store.memberships[adminMembershipID] = team.Membership{ID: adminMembershipID, UserID: actorID, TeamID: teamID, Role: team.RoleAdmin, Status: team.MembershipStatusActive, EffectiveAt: now.Add(-time.Hour)}
	service := NewService(store, allowAuthorizer{}, fixedClock{now})

	got, err := service.GrantMembership(context.Background(), actor, "grant-team-admin", GrantMembership{TeamID: teamID, UserID: targetID, Role: team.RoleDeveloper})
	require.NoError(t, err)
	require.Equal(t, operation.StatusSucceeded, got.Status)
	require.Len(t, store.memberships, 2)
	var created team.Membership
	for _, membership := range store.memberships {
		if membership.UserID == targetID {
			created = membership
		}
	}
	require.Equal(t, team.RoleDeveloper, created.Role)
	require.Equal(t, "control-plane-command", created.Source)
	require.Equal(t, 1, created.Version)
	require.Len(t, store.outbox, 1)
	require.Equal(t, outbox.EventMembershipGranted, store.outbox[0].EventType)
}

func TestMembershipCommandsRecheckAdminInsideTransaction(t *testing.T) {
	now := time.Date(2026, 8, 19, 12, 0, 0, 0, time.UTC)
	actorID, teamID, membershipID, targetID := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	store := newMemoryStore()
	store.teams[teamID] = activeTeam(teamID, now)
	store.users[targetID] = activeUser(targetID)
	store.memberships[membershipID] = team.Membership{ID: membershipID, UserID: actorID, TeamID: teamID, Role: team.RoleDeveloper, Status: team.MembershipStatusActive, EffectiveAt: now.Add(-time.Hour)}
	service := NewService(store, allowAuthorizer{}, fixedClock{now})
	_, err := service.GrantMembership(context.Background(), teamActor(actorID, teamID, membershipID, "request-demoted"), "demoted-grant", GrantMembership{TeamID: teamID, UserID: targetID, Role: team.RoleViewer})
	require.ErrorIs(t, err, authorization.ErrTeamAdminRequired)
	require.Len(t, store.memberships, 1)
}

func TestGrantMembershipAllowsPlatformAdminWithoutMembership(t *testing.T) {
	now := time.Date(2026, 8, 19, 12, 0, 0, 0, time.UTC)
	actor := platformActor(uuid.New(), "request-platform-grant")
	teamID, targetID := uuid.New(), uuid.New()
	store := newMemoryStore()
	store.teams[teamID] = activeTeam(teamID, now)
	store.users[targetID] = activeUser(targetID)
	service := NewService(store, allowAuthorizer{}, fixedClock{now})

	_, err := service.GrantMembership(context.Background(), actor, "platform-grant", GrantMembership{TeamID: teamID, UserID: targetID, Role: team.RoleViewer})
	require.NoError(t, err)
	require.Equal(t, scope.ScopePlatform, actor.Scope.ScopeType)
	require.Nil(t, actor.Scope.MembershipID)
	require.Nil(t, actor.Scope.ActiveTeamID)
}

func TestRevokeMembershipRejectsStaleVersionWithoutOutbox(t *testing.T) {
	now := time.Date(2026, 8, 19, 12, 0, 0, 0, time.UTC)
	actor := platformActor(uuid.New(), "request-revoke")
	teamID, targetID, membershipID := uuid.New(), uuid.New(), uuid.New()
	store := newMemoryStore()
	store.teams[teamID] = activeTeam(teamID, now)
	store.users[targetID] = activeUser(targetID)
	store.memberships[membershipID] = team.Membership{ID: membershipID, TeamID: teamID, UserID: targetID, Role: team.RoleViewer, Status: team.MembershipStatusActive, EffectiveAt: now.Add(-time.Hour), Version: 2}
	service := NewService(store, allowAuthorizer{}, fixedClock{now})

	got, err := service.RevokeMembership(context.Background(), actor, "stale-revoke", RevokeMembership{TeamID: teamID, MembershipID: membershipID, ExpectedVersion: 1})
	require.ErrorIs(t, err, ErrConcurrentModification)
	require.Equal(t, operation.StatusFailed, got.Status)
	require.Equal(t, CodeConcurrentModification, got.ErrorCode)
	require.Equal(t, team.MembershipStatusActive, store.memberships[membershipID].Status)
	require.Empty(t, store.outbox)
}

func TestCreateTeamReplaysEquivalentKeyAndScopesKeysToActor(t *testing.T) {
	now := time.Date(2026, 8, 19, 12, 0, 0, 0, time.UTC)
	store := newMemoryStore()
	service := NewService(store, allowAuthorizer{}, fixedClock{now})
	firstActor := platformActor(uuid.New(), "first-request")

	first, err := service.CreateTeam(context.Background(), firstActor, "same-key", CreateTeam{Slug: "replay", Name: "Replay"})
	require.NoError(t, err)
	replayed, err := service.CreateTeam(context.Background(), firstActor, "same-key", CreateTeam{Slug: " REPLAY ", Name: "Replay"})
	require.NoError(t, err)
	require.Equal(t, first.ID, replayed.ID)
	require.Len(t, store.teams, 1)
	require.Len(t, store.outbox, 1)

	secondActor := platformActor(uuid.New(), "second-request")
	second, err := service.CreateTeam(context.Background(), secondActor, "same-key", CreateTeam{Slug: "other", Name: "Other"})
	require.NoError(t, err)
	require.NotEqual(t, first.ID, second.ID)
	require.Len(t, store.teams, 2)
}

func TestCreateTeamRejectsDifferentPayloadForExistingKey(t *testing.T) {
	now := time.Date(2026, 8, 19, 12, 0, 0, 0, time.UTC)
	actor := platformActor(uuid.New(), "request-conflict")
	store := newMemoryStore()
	service := NewService(store, allowAuthorizer{}, fixedClock{now})

	_, err := service.CreateTeam(context.Background(), actor, "conflict", CreateTeam{Slug: "first", Name: "First"})
	require.NoError(t, err)
	_, err = service.CreateTeam(context.Background(), actor, "conflict", CreateTeam{Slug: "second", Name: "Second"})
	require.ErrorIs(t, err, ErrIdempotencyConflict)
	require.Len(t, store.teams, 1)
	require.Len(t, store.outbox, 1)
}

func TestGrantMembershipExpectedFailureCommitsOperationWithoutOutbox(t *testing.T) {
	now := time.Date(2026, 8, 19, 12, 0, 0, 0, time.UTC)
	actor := platformActor(uuid.New(), "request-duplicate")
	teamID, targetID := uuid.New(), uuid.New()
	store := newMemoryStore()
	store.teams[teamID] = activeTeam(teamID, now)
	store.users[targetID] = activeUser(targetID)
	store.memberships[uuid.New()] = team.Membership{ID: uuid.New(), TeamID: teamID, UserID: targetID, Status: team.MembershipStatusActive, EffectiveAt: now.Add(-time.Hour), Version: 1}
	service := NewService(store, allowAuthorizer{}, fixedClock{now})

	got, err := service.GrantMembership(context.Background(), actor, "duplicate", GrantMembership{TeamID: teamID, UserID: targetID, Role: team.RoleViewer})
	require.ErrorIs(t, err, ErrMembershipAlreadyActive)
	require.Equal(t, operation.StatusFailed, got.Status)
	require.Equal(t, CodeMembershipAlreadyActive, got.ErrorCode)
	require.Len(t, store.memberships, 1)
	require.Empty(t, store.outbox)
}

func TestGrantMembershipUnknownUserCommitsFailedOperationWithoutForeignKeyTarget(t *testing.T) {
	now := time.Date(2026, 8, 19, 12, 0, 0, 0, time.UTC)
	actor := platformActor(uuid.New(), "request-missing-user")
	teamID := uuid.New()
	store := newMemoryStore()
	store.teams[teamID] = activeTeam(teamID, now)
	service := NewService(store, allowAuthorizer{}, fixedClock{now})

	got, err := service.GrantMembership(context.Background(), actor, "missing-user", GrantMembership{TeamID: teamID, UserID: uuid.New(), Role: team.RoleViewer})
	require.ErrorIs(t, err, identity.ErrUserNotFound)
	require.Equal(t, operation.StatusFailed, got.Status)
	require.Equal(t, CodeUserNotFound, got.ErrorCode)
	require.Nil(t, got.TargetUserID)
	require.Empty(t, store.outbox)
}

func TestCreateTeamInfrastructureFailureRollsBackOperationMutationAndOutbox(t *testing.T) {
	now := time.Date(2026, 8, 19, 12, 0, 0, 0, time.UTC)
	store := newMemoryStore()
	store.failOutbox = errors.New("outbox unavailable")
	service := NewService(store, allowAuthorizer{}, fixedClock{now})

	_, err := service.CreateTeam(context.Background(), platformActor(uuid.New(), "request-rollback"), "rollback", CreateTeam{Slug: "rollback", Name: "Rollback"})
	require.EqualError(t, err, "outbox unavailable")
	require.Empty(t, store.operations)
	require.Empty(t, store.teams)
	require.Empty(t, store.outbox)
}

func TestCommandsRejectUnauthorizedAndInvalidIdempotencyKeys(t *testing.T) {
	now := time.Date(2026, 8, 19, 12, 0, 0, 0, time.UTC)
	actor := platformActor(uuid.New(), "request-denied")
	store := newMemoryStore()
	service := NewService(store, denyAuthorizer{err: authorization.ErrPlatformRoleRequired}, fixedClock{now})

	_, err := service.CreateTeam(context.Background(), actor, "", CreateTeam{Slug: "denied", Name: "Denied"})
	require.ErrorIs(t, err, ErrIdempotencyKeyRequired)
	_, err = service.CreateTeam(context.Background(), actor, "denied", CreateTeam{Slug: "denied", Name: "Denied"})
	require.ErrorIs(t, err, authorization.ErrPlatformRoleRequired)
	require.Empty(t, store.operations)
}

type fixedClock struct{ now time.Time }

func (c fixedClock) Now() time.Time { return c.now }

type allowAuthorizer struct{}

func (allowAuthorizer) RequirePlatformAdmin(context.Context, authorization.Actor) error { return nil }
func (allowAuthorizer) CanManageTeam(context.Context, authorization.Actor, uuid.UUID) error {
	return nil
}

type denyAuthorizer struct{ err error }

func (a denyAuthorizer) RequirePlatformAdmin(context.Context, authorization.Actor) error {
	return a.err
}
func (a denyAuthorizer) CanManageTeam(context.Context, authorization.Actor, uuid.UUID) error {
	return a.err
}

type memoryStore struct {
	operations  map[string]operation.Operation
	teams       map[uuid.UUID]team.Team
	users       map[uuid.UUID]identity.User
	memberships map[uuid.UUID]team.Membership
	outbox      []outbox.Message
	failOutbox  error
}

func newMemoryStore() *memoryStore {
	return &memoryStore{operations: map[string]operation.Operation{}, teams: map[uuid.UUID]team.Team{}, users: map[uuid.UUID]identity.User{}, memberships: map[uuid.UUID]team.Membership{}}
}

func (s *memoryStore) RunCommand(ctx context.Context, op operation.Operation, prepare, fn func(persistence.CommandStore) error) (operation.Operation, error) {
	key := operationKey(op.ActorUserID, op.IdempotencyKey)
	if existing, exists := s.operations[key]; exists {
		if existing.CommandHash != op.CommandHash {
			return operation.Operation{}, persistence.ErrOperationIdempotencyConflict
		}
		return existing, nil
	}
	copy := s.clone()
	copy.operations[key] = op
	if err := prepare(copy); err != nil {
		if expected, ok := err.(*persistence.ExpectedFailureError); ok {
			current := copy.operations[key]
			current.Status, current.ErrorCode = operation.StatusFailed, expected.Code
			copy.operations[key] = current
			s.operations = copy.operations
			return current, expected
		}
		return operation.Operation{}, err
	}
	err := fn(copy)
	if expected, ok := err.(*persistence.ExpectedFailureError); ok {
		current := copy.operations[key]
		current.Status, current.ErrorCode = operation.StatusFailed, expected.Code
		copy.operations[key] = current
		s.operations = copy.operations
		return current, expected
	}
	if err != nil {
		return operation.Operation{}, err
	}
	s.operations, s.teams, s.users, s.memberships, s.outbox = copy.operations, copy.teams, copy.users, copy.memberships, copy.outbox
	return s.operations[key], nil
}

func (s *memoryStore) FindOperationByIdempotency(_ context.Context, actorID uuid.UUID, key string) (operation.Operation, error) {
	op, ok := s.operations[operationKey(actorID, key)]
	if !ok {
		return operation.Operation{}, gorm.ErrRecordNotFound
	}
	return op, nil
}
func (s *memoryStore) CreateOperation(context.Context, operation.Operation) error {
	return errors.New("not used")
}
func (s *memoryStore) UpdateOperationStatus(_ context.Context, id uuid.UUID, status operation.Status, code string, _ time.Time) error {
	for key, op := range s.operations {
		if op.ID == id {
			op.Status, op.ErrorCode = status, code
			s.operations[key] = op
			return nil
		}
	}
	return gorm.ErrRecordNotFound
}
func (s *memoryStore) UpdateOperationTargets(_ context.Context, id uuid.UUID, teamID, targetUserID *uuid.UUID, _ time.Time) error {
	for key, op := range s.operations {
		if op.ID == id {
			op.TeamID, op.TargetUserID = teamID, targetUserID
			s.operations[key] = op
			return nil
		}
	}
	return gorm.ErrRecordNotFound
}
func (s *memoryStore) CreateTeam(_ context.Context, value team.Team) error {
	s.teams[value.ID] = value
	return nil
}
func (s *memoryStore) CreateMembership(_ context.Context, value team.Membership) error {
	s.memberships[value.ID] = value
	return nil
}
func (s *memoryStore) CreateOutbox(_ context.Context, value outbox.Message) error {
	if s.failOutbox != nil {
		return s.failOutbox
	}
	s.outbox = append(s.outbox, value)
	return nil
}
func (s *memoryStore) FindUser(_ context.Context, id uuid.UUID) (identity.User, error) {
	value, ok := s.users[id]
	if !ok {
		return identity.User{}, identity.ErrUserNotFound
	}
	return value, nil
}
func (s *memoryStore) FindTeam(_ context.Context, id uuid.UUID) (team.Team, error) {
	value, ok := s.teams[id]
	if !ok {
		return team.Team{}, gorm.ErrRecordNotFound
	}
	return value, nil
}
func (s *memoryStore) FindActiveMembership(_ context.Context, userID, teamID uuid.UUID) (team.Membership, error) {
	for _, value := range s.memberships {
		if value.UserID == userID && value.TeamID == teamID && value.Status == team.MembershipStatusActive {
			return value, nil
		}
	}
	return team.Membership{}, gorm.ErrRecordNotFound
}
func (s *memoryStore) FindActiveMembershipForUpdate(ctx context.Context, userID, teamID uuid.UUID) (team.Membership, error) {
	return s.FindActiveMembership(ctx, userID, teamID)
}
func (s *memoryStore) RevokeMembership(_ context.Context, id uuid.UUID, expectedVersion int, at time.Time) (team.Membership, error) {
	value, ok := s.memberships[id]
	if !ok || value.Status != team.MembershipStatusActive || value.Version != expectedVersion {
		return team.Membership{}, persistence.ErrMembershipVersionConflict
	}
	value.Status, value.Version, value.UpdatedAt = team.MembershipStatusRevoked, value.Version+1, at
	s.memberships[id] = value
	return value, nil
}
func (s *memoryStore) FindActiveOrAnyMembership(_ context.Context, id uuid.UUID) (team.Membership, error) {
	value, ok := s.memberships[id]
	if !ok {
		return team.Membership{}, gorm.ErrRecordNotFound
	}
	return value, nil
}
func (s *memoryStore) FindEffectivePlatformAdmin(context.Context, uuid.UUID, time.Time) (team.PlatformRoleBinding, error) {
	return team.PlatformRoleBinding{}, team.ErrPlatformRoleRequired
}
func (s *memoryStore) clone() *memoryStore {
	result := newMemoryStore()
	for key, value := range s.operations {
		result.operations[key] = value
	}
	for key, value := range s.teams {
		result.teams[key] = value
	}
	for key, value := range s.users {
		result.users[key] = value
	}
	for key, value := range s.memberships {
		result.memberships[key] = value
	}
	result.outbox, result.failOutbox = append([]outbox.Message(nil), s.outbox...), s.failOutbox
	return result
}

func platformActor(userID uuid.UUID, requestID string) authorization.Actor {
	return authorization.Actor{UserID: userID, Scope: scope.RequestScope{ActorUserID: userID, ScopeType: scope.ScopePlatform, RequestID: requestID}}
}
func teamActor(userID, teamID, membershipID uuid.UUID, requestID string) authorization.Actor {
	role := team.RoleAdmin
	return authorization.Actor{UserID: userID, Scope: scope.RequestScope{ActorUserID: userID, ScopeType: scope.ScopeTeam, ActiveTeamID: &teamID, MembershipID: &membershipID, MembershipRole: &role, RequestID: requestID}}
}
func activeUser(id uuid.UUID) identity.User {
	return identity.User{ID: id, Status: identity.UserStatusActive}
}
func activeTeam(id uuid.UUID, now time.Time) team.Team {
	return team.Team{ID: id, Slug: "target", Name: "Target", Status: team.TeamStatusActive, ConfigVersion: 1, CreatedAt: now, UpdatedAt: now}
}
func operationKey(actorID uuid.UUID, key string) string { return actorID.String() + ":" + key }
func onlyTeam(t *testing.T, store *memoryStore) team.Team {
	t.Helper()
	for _, value := range store.teams {
		return value
	}
	t.Fatal("expected team")
	return team.Team{}
}
func onlyMembership(t *testing.T, store *memoryStore) team.Membership {
	t.Helper()
	for _, value := range store.memberships {
		return value
	}
	t.Fatal("expected membership")
	return team.Membership{}
}
