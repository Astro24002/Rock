package operation_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/scope"
)

func TestOperationFixedTypesAndStatuses(t *testing.T) {
	for _, value := range []operation.Type{operation.TypeTeamCreate, operation.TypeMembershipGrant, operation.TypeMembershipRevoke} {
		if !value.Valid() {
			t.Errorf("type %q should be valid", value)
		}
	}
	for _, value := range []operation.Status{operation.StatusPending, operation.StatusSucceeded, operation.StatusFailed} {
		if !value.Valid() {
			t.Errorf("status %q should be valid", value)
		}
	}
	for _, value := range []string{"team.delete", "", "published"} {
		if operation.Type(value).Valid() || operation.Status(value).Valid() {
			t.Errorf("value %q should be invalid", value)
		}
	}
}

func TestOperationValidatesRequiredFieldsAndFailedErrorCode(t *testing.T) {
	base := operation.Operation{
		ID: uuid.New(), Type: operation.TypeTeamCreate, Status: operation.StatusSucceeded,
		ActorUserID: uuid.New(), ScopeType: scope.ScopePlatform, RequestID: "req-1",
		IdempotencyKey: "idem-1", CommandHash: [32]byte{1}, CommandPayload: []byte(`{"name":"Team"}`),
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
	}
	if err := base.Validate(); err != nil {
		t.Fatalf("valid operation rejected: %v", err)
	}
	base.ID = uuid.Nil
	if err := base.Validate(); err == nil {
		t.Fatal("nil operation ID accepted")
	}
	base = operation.Operation{ID: uuid.New(), Type: operation.TypeTeamCreate, Status: operation.StatusFailed, ActorUserID: uuid.New(), ScopeType: scope.ScopePlatform, RequestID: "req", IdempotencyKey: "key", CommandHash: [32]byte{1}, CommandPayload: []byte(`{}`), CreatedAt: time.Now(), UpdatedAt: time.Now()}
	if err := base.Validate(); err == nil {
		t.Fatal("failed operation without error code accepted")
	}
}

func TestMembershipOperationAllowsUnresolvedReferencesOnlyBeforeSuccess(t *testing.T) {
	teamID := uuid.New()
	base := operation.Operation{
		ID: uuid.New(), Type: operation.TypeMembershipGrant, ActorUserID: uuid.New(), ScopeType: scope.ScopePlatform,
		RequestID: "req", IdempotencyKey: "key", CommandHash: [32]byte{1}, CommandPayload: []byte(`{}`),
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
	}
	base.Status = operation.StatusPending
	if err := base.Validate(); err != nil {
		t.Fatalf("pending operation without resolved references rejected: %v", err)
	}
	base.Status = operation.StatusSucceeded
	if err := base.Validate(); err == nil {
		t.Fatal("succeeded operation without resolved references accepted")
	}
	base.TeamID = &teamID
	base.TargetUserID = &teamID
	if err := base.Validate(); err != nil {
		t.Fatalf("succeeded operation with resolved references rejected: %v", err)
	}
}
