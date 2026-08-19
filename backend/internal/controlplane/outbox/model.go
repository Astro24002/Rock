package outbox

import (
	"errors"
	"time"

	"github.com/google/uuid"
)

type EventType string

const (
	EventTeamCreated       EventType = "team.created"
	EventMembershipGranted EventType = "membership.granted"
	EventMembershipRevoked EventType = "membership.revoked"
)

const (
	EventTypeTeamCreated       = EventTeamCreated
	EventTypeMembershipGranted = EventMembershipGranted
	EventTypeMembershipRevoked = EventMembershipRevoked
)

func (e EventType) Valid() bool {
	return e == EventTeamCreated || e == EventMembershipGranted || e == EventMembershipRevoked
}

type AggregateType string

const (
	AggregateTypeTeam       AggregateType = "team"
	AggregateTypeMembership AggregateType = "membership"
)

const (
	AggregateTeam       = AggregateTypeTeam
	AggregateMembership = AggregateTypeMembership
)

func (a AggregateType) Valid() bool { return a == AggregateTypeTeam || a == AggregateTypeMembership }

type Status string

const (
	StatusPending    Status = "pending"
	StatusProcessing Status = "processing"
	StatusPublished  Status = "published"
	StatusFailed     Status = "failed"
)

func (s Status) Valid() bool {
	return s == StatusPending || s == StatusProcessing || s == StatusPublished || s == StatusFailed
}

type Message struct {
	ID            uuid.UUID
	OperationID   uuid.UUID
	EventType     EventType
	AggregateType AggregateType
	AggregateID   uuid.UUID
	Payload       []byte
	Status        Status
	Attempts      int
	AvailableAt   time.Time
	LastError     string
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

func (m Message) Validate() error {
	if m.ID == uuid.Nil || m.OperationID == uuid.Nil || m.AggregateID == uuid.Nil || !m.EventType.Valid() || !m.AggregateType.Valid() || len(m.Payload) == 0 {
		return errors.New("outbox message identity is invalid")
	}
	if m.Status != "" && !m.Status.Valid() {
		return errors.New("outbox status is invalid")
	}
	if m.Attempts < 0 || (!m.AvailableAt.IsZero() && m.AvailableAt.Location() != time.UTC) {
		return errors.New("outbox retry state is invalid")
	}
	if (m.EventType == EventTeamCreated && m.AggregateType != AggregateTypeTeam) || (m.EventType != EventTeamCreated && m.AggregateType != AggregateTypeMembership) {
		return errors.New("event aggregate mismatch")
	}
	return nil
}
