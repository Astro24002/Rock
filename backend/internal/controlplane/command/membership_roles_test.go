package command

import (
	"context"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/authorization"
	"rock/internal/controlplane/team"
	"testing"
)

func TestMembershipRoleChangesStayWithinScope(t *testing.T) {
	f, ctx := newEnvironmentFixture(t), context.Background()
	platform := systemArgoAdmin(t, f)
	roles := team.Roles(team.RoleRelease, team.RoleDeveloper, team.RoleAdmin)
	change := GrantMembership{MembershipID: f.owner.Scope.MembershipID, TeamID: f.teamID, UserID: f.owner.UserID, ExpectedVersion: 1, Role: roles}
	_, err := f.service.GrantMembership(ctx, f.admin, "cannot-elevate", change)
	require.ErrorIs(t, err, authorization.ErrPlatformRoleRequired)
	op, err := f.service.GrantMembership(ctx, platform, "set-roles", change)
	require.NoError(t, err)
	replay, err := f.service.GrantMembership(ctx, platform, "set-roles", change)
	require.NoError(t, err)
	require.Equal(t, op.ID, replay.ID)
	_, err = f.service.GrantMembership(ctx, platform, "stale", change)
	require.ErrorIs(t, err, ErrConcurrentModification)
	m, err := f.repo.FindEffectiveMembership(ctx, f.owner.UserID, f.teamID, f.now)
	require.NoError(t, err)
	require.Equal(t, roles, m.Membership.Role)
	require.Equal(t, 2, m.Membership.Version)
	require.Equal(t, *change.MembershipID, m.Membership.ID)
	list, err := f.repo.ListAccountMemberships(ctx, f.teamID)
	require.NoError(t, err)
	found := false
	for _, v := range list {
		if v.ID == m.Membership.ID.String() {
			found = true
			require.Equal(t, roles.List(), v.Roles)
			require.Equal(t, "admin", v.Role)
		}
	}
	require.True(t, found)
	change.ExpectedVersion = 2
	change.Role = team.RoleViewer
	_, err = f.service.GrantMembership(ctx, f.admin, "cannot-demote", change)
	require.ErrorIs(t, err, authorization.ErrPlatformRoleRequired)
	_, err = f.service.RevokeMembership(ctx, f.admin, "cannot-revoke", RevokeMembership{TeamID: f.teamID, MembershipID: m.Membership.ID, ExpectedVersion: 2})
	require.ErrorIs(t, err, authorization.ErrPlatformRoleRequired)
	_, err = f.service.GrantMembership(ctx, platform, "demote", change)
	require.NoError(t, err)
	require.ErrorIs(t, f.service.authorizeDelivery(ctx, f.owner, f.teamID), authorization.ErrTeamDeveloperRequired)
	change.ExpectedVersion = 3
	change.Role = team.RoleDeveloper
	_, err = f.service.GrantMembership(ctx, f.admin, "restore-dev", change)
	require.NoError(t, err)
	require.NoError(t, f.service.authorizeDelivery(ctx, f.owner, f.teamID))
}
