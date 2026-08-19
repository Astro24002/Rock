package authorization_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/authorization"
	"rock/internal/controlplane/scope"
	"rock/internal/controlplane/team"
)

func TestRequirePlatformAdminAllowsActivePlatformRole(t *testing.T) {
	now := time.Date(2026, 8, 19, 12, 0, 0, 0, time.UTC)
	userID := uuid.New()
	reader := &fakePlatformRoleReader{binding: activePlatformAdmin(userID, now)}
	service := authorization.NewService(reader, &fakeMembershipReader{}, fixedClock{now})
	actor := authorization.Actor{UserID: userID, Scope: platformScope(userID)}

	require.NoError(t, service.RequirePlatformAdmin(context.Background(), actor))
}

func TestRequirePlatformAdminDeniesExpiredOrRevokedPlatformRole(t *testing.T) {
	now := time.Date(2026, 8, 19, 12, 0, 0, 0, time.UTC)
	userID := uuid.New()
	for _, binding := range []team.PlatformRoleBinding{
		{UserID: userID, Role: team.PlatformRoleAdmin, Scope: team.PlatformScopePlatform, Status: team.BindingStatusExpired, EffectiveAt: now.Add(-time.Hour)},
		{UserID: userID, Role: team.PlatformRoleAdmin, Scope: team.PlatformScopePlatform, Status: team.BindingStatusRevoked, EffectiveAt: now.Add(-time.Hour)},
	} {
		service := authorization.NewService(&fakePlatformRoleReader{binding: binding}, &fakeMembershipReader{}, fixedClock{now})
		err := service.RequirePlatformAdmin(context.Background(), authorization.Actor{UserID: userID, Scope: platformScope(userID)})
		require.ErrorIs(t, err, authorization.ErrPlatformRoleRequired)
	}
}

func TestRequireTeamAdminAllowsMatchingActiveAdminScope(t *testing.T) {
	now := time.Date(2026, 8, 19, 12, 0, 0, 0, time.UTC)
	userID, teamID, membershipID := uuid.New(), uuid.New(), uuid.New()
	actor := authorization.Actor{UserID: userID, Scope: scope.RequestScope{
		ActorUserID: userID, ScopeType: scope.ScopeTeam, ActiveTeamID: uuidPointer(teamID),
		MembershipID: uuidPointer(membershipID), MembershipRole: rolePointer(team.RoleAdmin),
	}}

	service := authorization.NewService(&fakePlatformRoleReader{err: authorization.ErrPlatformRoleRequired}, &fakeMembershipReader{context: team.MembershipContext{Team: team.Team{ID: teamID, Status: team.TeamStatusActive}, Membership: team.Membership{ID: membershipID, UserID: userID, TeamID: teamID, Role: team.RoleAdmin, Status: team.MembershipStatusActive, EffectiveAt: now.Add(-time.Hour)}}}, fixedClock{now})
	require.NoError(t, service.RequireTeamAdmin(context.Background(), actor, teamID))
}

func TestRequireTeamAdminDeniesViewerExpiredRevokedAndMismatchedScopes(t *testing.T) {
	now := time.Date(2026, 8, 19, 12, 0, 0, 0, time.UTC)
	userID, teamID := uuid.New(), uuid.New()
	tests := []struct {
		name  string
		scope scope.RequestScope
	}{
		{name: "viewer", scope: teamScope(userID, teamID, team.RoleViewer, now.Add(-time.Hour), nil)},
		{name: "expired", scope: teamScope(userID, teamID, team.RoleAdmin, now.Add(-time.Hour), timePointer(now))},
		{name: "revoked", scope: teamScopeWithStatus(userID, teamID, team.RoleAdmin, team.MembershipStatusRevoked, now.Add(-time.Hour), nil)},
		{name: "target mismatch", scope: teamScope(userID, uuid.New(), team.RoleAdmin, now.Add(-time.Hour), nil)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			membershipTeamID := teamID
			if tt.name == "target mismatch" {
				membershipTeamID = *tt.scope.ActiveTeamID
			}
			service := authorization.NewService(&fakePlatformRoleReader{err: authorization.ErrPlatformRoleRequired}, &fakeMembershipReader{context: team.MembershipContext{Team: team.Team{ID: membershipTeamID, Status: team.TeamStatusActive}, Membership: team.Membership{ID: *tt.scope.MembershipID, UserID: userID, TeamID: membershipTeamID, Role: *tt.scope.MembershipRole, Status: membershipStatus(tt.name), EffectiveAt: now.Add(-time.Hour), ExpiresAt: membershipExpiry(tt.name, now)}}}, fixedClock{now})
			err := service.RequireTeamAdmin(context.Background(), authorization.Actor{UserID: userID, Scope: tt.scope}, teamID)
			require.ErrorIs(t, err, authorization.ErrTeamAdminRequired)
		})
	}
}

func TestCanManageTeamAllowsPlatformOrMatchingTeamAdminWithoutSynthesizingMembership(t *testing.T) {
	now := time.Date(2026, 8, 19, 12, 0, 0, 0, time.UTC)
	userID, teamID := uuid.New(), uuid.New()
	platform := platformScope(userID)
	service := authorization.NewService(&fakePlatformRoleReader{binding: activePlatformAdmin(userID, now)}, &fakeMembershipReader{}, fixedClock{now})
	actor := authorization.Actor{UserID: userID, Scope: platform}
	require.NoError(t, service.CanManageTeam(context.Background(), actor, teamID))
	require.Equal(t, scope.ScopePlatform, actor.Scope.ScopeType)
	require.Nil(t, actor.Scope.ActiveTeamID)
	require.Nil(t, actor.Scope.MembershipID)
	require.Nil(t, actor.Scope.MembershipRole)
}

func TestPlatformScopeCannotContainMembershipFields(t *testing.T) {
	userID, teamID, membershipID := uuid.New(), uuid.New(), uuid.New()
	actor := authorization.Actor{UserID: userID, Scope: scope.RequestScope{
		ActorUserID: userID, ScopeType: scope.ScopePlatform, ActiveTeamID: uuidPointer(teamID), MembershipID: uuidPointer(membershipID),
	}}
	now := time.Now().UTC()
	service := authorization.NewService(&fakePlatformRoleReader{binding: activePlatformAdmin(userID, now)}, &fakeMembershipReader{}, fixedClock{now})
	require.ErrorIs(t, service.RequirePlatformAdmin(context.Background(), actor), authorization.ErrPlatformRoleRequired)
}

type fakePlatformRoleReader struct {
	binding team.PlatformRoleBinding
	err     error
}

type fakeMembershipReader struct {
	context team.MembershipContext
	err     error
}

func (r *fakeMembershipReader) FindEffectiveMembership(context.Context, uuid.UUID, uuid.UUID, time.Time) (team.MembershipContext, error) {
	return r.context, r.err
}

func (r *fakePlatformRoleReader) FindEffectivePlatformAdmin(context.Context, uuid.UUID, time.Time) (team.PlatformRoleBinding, error) {
	return r.binding, r.err
}

type fixedClock struct{ now time.Time }

func (c fixedClock) Now() time.Time { return c.now }

func activePlatformAdmin(userID uuid.UUID, now time.Time) team.PlatformRoleBinding {
	return team.PlatformRoleBinding{ID: uuid.New(), UserID: userID, Role: team.PlatformRoleAdmin, Scope: team.PlatformScopePlatform, Status: team.BindingStatusActive, EffectiveAt: now.Add(-time.Hour)}
}

func platformScope(userID uuid.UUID) scope.RequestScope {
	return scope.RequestScope{ActorUserID: userID, ScopeType: scope.ScopePlatform}
}

func teamScope(userID, teamID uuid.UUID, role team.Role, effectiveAt time.Time, expiresAt *time.Time) scope.RequestScope {
	return teamScopeWithStatus(userID, teamID, role, team.MembershipStatusActive, effectiveAt, expiresAt)
}

func teamScopeWithStatus(userID, teamID uuid.UUID, role team.Role, status team.MembershipStatus, effectiveAt time.Time, expiresAt *time.Time) scope.RequestScope {
	membershipID := uuid.New()
	return scope.RequestScope{ActorUserID: userID, ScopeType: scope.ScopeTeam, ActiveTeamID: uuidPointer(teamID), MembershipID: uuidPointer(membershipID), MembershipRole: rolePointer(role), AuthenticatedAt: time.Now()}
}

func membershipStatus(name string) team.MembershipStatus {
	if name == "revoked" {
		return team.MembershipStatusRevoked
	}
	return team.MembershipStatusActive
}

func membershipExpiry(name string, now time.Time) *time.Time {
	if name == "expired" {
		return timePointer(now)
	}
	return nil
}

func uuidPointer(value uuid.UUID) *uuid.UUID { return &value }
func rolePointer(value team.Role) *team.Role { return &value }
func timePointer(value time.Time) *time.Time { return &value }
