package operation

import (
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"rock/internal/controlplane/scope"
)

type Type string

type ScopeType = scope.ScopeType

const (
	ScopeTeam     = scope.ScopeTeam
	ScopePlatform = scope.ScopePlatform
)

const (
	TypeTeamCreate       Type = "team.create"
	TypeMembershipGrant  Type = "membership.grant"
	TypeMembershipRevoke Type = "membership.revoke"
)

const (
	OperationTypeTeamCreate       = TypeTeamCreate
	OperationTypeMembershipGrant  = TypeMembershipGrant
	OperationTypeMembershipRevoke = TypeMembershipRevoke
)

func (t Type) Valid() bool {
	return t == TypeTeamCreate || t == TypeMembershipGrant || t == TypeMembershipRevoke
}

type Status string

const (
	StatusPending   Status = "pending"
	StatusSucceeded Status = "succeeded"
	StatusFailed    Status = "failed"
)

const (
	OperationStatusPending   = StatusPending
	OperationStatusSucceeded = StatusSucceeded
	OperationStatusFailed    = StatusFailed
)

func (s Status) Valid() bool { return s == StatusPending || s == StatusSucceeded || s == StatusFailed }

// Input is the validated command identity and canonical payload used for hashing.
type Input struct {
	Type        Type
	ActorUserID uuid.UUID
	ScopeType   scope.ScopeType
	// TeamID and TargetUserID are resolved foreign-key references. They are required
	// for successful membership operations and may be nil for unresolved failures.
	TeamID         *uuid.UUID
	TargetUserID   *uuid.UUID
	RequestID      string
	IdempotencyKey string
	CommandHash    [32]byte
	CommandPayload []byte
}

type Operation struct {
	ID          uuid.UUID
	Type        Type
	Status      Status
	ActorUserID uuid.UUID
	ScopeType   scope.ScopeType
	// TeamID and TargetUserID are resolved foreign-key references. They are required
	// for successful membership operations and may be nil for unresolved failures.
	TeamID         *uuid.UUID
	TargetUserID   *uuid.UUID
	RequestID      string
	IdempotencyKey string
	CommandHash    [32]byte
	CommandPayload []byte
	ErrorCode      string
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

func (o Operation) Validate() error {
	if o.ID == uuid.Nil || !o.Type.Valid() || !o.Status.Valid() || o.ActorUserID == uuid.Nil {
		return errors.New("operation identity is invalid")
	}
	if o.ScopeType != scope.ScopePlatform && o.ScopeType != scope.ScopeTeam {
		return errors.New("operation scope is invalid")
	}
	if o.RequestID == "" || o.IdempotencyKey == "" || len(o.CommandPayload) == 0 || o.CommandHash == [32]byte{} {
		return errors.New("operation correlation data is incomplete")
	}
	if o.CreatedAt.IsZero() || o.UpdatedAt.IsZero() || o.CreatedAt.Location() != time.UTC || o.UpdatedAt.Location() != time.UTC {
		return errors.New("operation timestamps must be UTC")
	}
	if o.Status == StatusFailed && o.ErrorCode == "" {
		return errors.New("failed operation requires an error code")
	}
	if o.Status != StatusFailed && o.ErrorCode != "" {
		return errors.New("error code only applies to failed operations")
	}
	switch o.Type {
	case TypeTeamCreate:
		if o.ScopeType != scope.ScopePlatform || o.TeamID != nil || o.TargetUserID != nil {
			return errors.New("team creation operation has invalid scope or targets")
		}
	case TypeMembershipGrant, TypeMembershipRevoke:
		if o.TeamID != nil && *o.TeamID == uuid.Nil {
			return errors.New("membership operation team is invalid")
		}
		if o.TargetUserID != nil && *o.TargetUserID == uuid.Nil {
			return errors.New("membership operation target user is invalid")
		}
		if o.Status == StatusSucceeded && (o.TeamID == nil || o.TargetUserID == nil) {
			return errors.New("successful membership operation requires team and target user")
		}
	}
	return nil
}

func (o Operation) String() string { return fmt.Sprintf("operation %s", o.ID) }
