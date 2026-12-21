package team

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
)

type Clock interface {
	Now() time.Time
}

type Reader interface {
	ListEffectiveMemberships(context.Context, uuid.UUID, time.Time) ([]MembershipContext, error)
	FindEffectiveMembership(context.Context, uuid.UUID, uuid.UUID, time.Time) (MembershipContext, error)
}

type WorkspaceOwnerReader interface {
	ListWorkspaceOwners(context.Context, uuid.UUID, time.Time) ([]WorkspaceOwner, error)
}

var ErrWorkspaceOwnerReaderUnavailable = errors.New("workspace owner reader unavailable")

type Service struct {
	reader Reader
	clock  Clock
}

func NewService(reader Reader, clock Clock) *Service {
	return &Service{reader: reader, clock: clock}
}

func (s *Service) ListEffectiveMemberships(ctx context.Context, userID uuid.UUID) ([]MembershipContext, error) {
	return s.reader.ListEffectiveMemberships(ctx, userID, s.clock.Now().UTC())
}

func (s *Service) ResolveEffectiveMembership(ctx context.Context, userID, teamID uuid.UUID) (MembershipContext, error) {
	return s.reader.FindEffectiveMembership(ctx, userID, teamID, s.clock.Now().UTC())
}

func (s *Service) ListWorkspaceOwners(ctx context.Context, teamID uuid.UUID) ([]WorkspaceOwner, error) {
	reader, ok := s.reader.(WorkspaceOwnerReader)
	if !ok {
		return nil, ErrWorkspaceOwnerReaderUnavailable
	}
	return reader.ListWorkspaceOwners(ctx, teamID, s.clock.Now().UTC())
}
