package authorization

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"rock/internal/controlplane/scope"
	"rock/internal/controlplane/team"
)

var (
	ErrPlatformRoleRequired = team.ErrPlatformRoleRequired
	ErrTeamAdminRequired    = errors.New("team admin required")
)

type Actor struct {
	UserID uuid.UUID
	Scope  scope.RequestScope
}

type PlatformRoleReader interface {
	FindEffectivePlatformAdmin(context.Context, uuid.UUID, time.Time) (team.PlatformRoleBinding, error)
}

type MembershipReader interface {
	FindEffectiveMembership(context.Context, uuid.UUID, uuid.UUID, time.Time) (team.MembershipContext, error)
}

type Clock interface {
	Now() time.Time
}

type Service struct {
	platformRoles PlatformRoleReader
	memberships   MembershipReader
	clock         Clock
}

func NewService(platformRoles PlatformRoleReader, memberships MembershipReader, clock Clock) *Service {
	return &Service{platformRoles: platformRoles, memberships: memberships, clock: clock}
}

func (s *Service) RequirePlatformAdmin(ctx context.Context, actor Actor) error {
	if !validPlatformScope(actor) {
		return ErrPlatformRoleRequired
	}

	binding, err := s.platformRoles.FindEffectivePlatformAdmin(ctx, actor.UserID, s.clock.Now().UTC())
	if errors.Is(err, team.ErrPlatformRoleRequired) {
		return ErrPlatformRoleRequired
	}
	if err != nil {
		return err
	}
	if binding.UserID != actor.UserID || binding.Role != team.PlatformRoleAdmin || binding.Scope != team.PlatformScopePlatform || binding.Status != team.BindingStatusActive || !binding.EffectiveAtTime(s.clock.Now().UTC()) {
		return ErrPlatformRoleRequired
	}
	return nil
}

func (s *Service) RequireTeamAdmin(ctx context.Context, actor Actor, teamID uuid.UUID) error {
	if !validTeamScope(actor, teamID) || s.memberships == nil {
		return ErrTeamAdminRequired
	}

	membershipContext, err := s.memberships.FindEffectiveMembership(ctx, actor.UserID, teamID, s.clock.Now().UTC())
	if errors.Is(err, team.ErrAccessDenied) {
		return ErrTeamAdminRequired
	}
	if err != nil {
		return err
	}
	now := s.clock.Now().UTC()
	if membershipContext.Team.ID != teamID || membershipContext.Team.Status != team.TeamStatusActive ||
		membershipContext.Membership.ID != *actor.Scope.MembershipID ||
		membershipContext.Membership.TeamID != teamID || membershipContext.Membership.UserID != actor.UserID ||
		membershipContext.Membership.Role != team.RoleAdmin || !membershipContext.Membership.EffectiveAtTime(now) {
		return ErrTeamAdminRequired
	}
	return nil
}

func (s *Service) CanManageTeam(ctx context.Context, actor Actor, teamID uuid.UUID) error {
	if err := s.RequirePlatformAdmin(ctx, actor); err == nil {
		return nil
	} else if !errors.Is(err, ErrPlatformRoleRequired) {
		return err
	}
	return s.RequireTeamAdmin(ctx, actor, teamID)
}

func validPlatformScope(actor Actor) bool {
	return actor.UserID != uuid.Nil && actor.Scope.ActorUserID == actor.UserID && actor.Scope.ScopeType == scope.ScopePlatform &&
		actor.Scope.ActiveTeamID == nil && actor.Scope.MembershipID == nil && actor.Scope.MembershipRole == nil
}

func validTeamScope(actor Actor, teamID uuid.UUID) bool {
	return actor.UserID != uuid.Nil && teamID != uuid.Nil && actor.Scope.ActorUserID == actor.UserID && actor.Scope.ScopeType == scope.ScopeTeam &&
		actor.Scope.ActiveTeamID != nil && *actor.Scope.ActiveTeamID == teamID && actor.Scope.MembershipID != nil &&
		actor.Scope.MembershipRole != nil && *actor.Scope.MembershipRole == team.RoleAdmin
}
