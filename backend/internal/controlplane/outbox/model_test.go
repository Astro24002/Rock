package outbox_test

import (
	"github.com/google/uuid"
	"rock/internal/controlplane/outbox"
	"testing"
)

func TestOutboxFixedEventsAndStatuses(t *testing.T) {
	for _, value := range []outbox.EventType{outbox.EventTeamCreated, outbox.EventMembershipGranted, outbox.EventMembershipRevoked} {
		if !value.Valid() {
			t.Errorf("event %q should be valid", value)
		}
	}
	for _, value := range []outbox.Status{outbox.StatusPending, outbox.StatusProcessing, outbox.StatusPublished, outbox.StatusFailed} {
		if !value.Valid() {
			t.Errorf("status %q should be valid", value)
		}
	}
	if outbox.AggregateTypeTeam.Valid() == false || outbox.AggregateTypeMembership.Valid() == false {
		t.Fatal("aggregate constants should be valid")
	}
	message := outbox.Message{ID: uuid.New(), OperationID: uuid.New(), EventType: outbox.EventTeamCreated, AggregateType: outbox.AggregateTypeTeam, AggregateID: uuid.New(), Payload: []byte(`{}`)}
	if err := message.Validate(); err != nil {
		t.Fatalf("valid message rejected: %v", err)
	}
	message.AggregateType = outbox.AggregateTypeMembership
	if err := message.Validate(); err == nil {
		t.Fatal("team event with membership aggregate accepted")
	}
}
