package command

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/delivery"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/team"
)

func TestApprovalPolicyReplay(t *testing.T) {
	f, ctx := newEnvironmentFixture(t), context.Background()
	publisher := f.member(t, "publisher@example.org", f.teamID, team.RoleRelease)
	reviewer := f.member(t, "reviewer@example.org", f.teamID, team.RoleRelease)
	env := credential.DeliveryEnvironment{ID: uuid.NewString(), TeamID: f.teamID.String(), Name: "review", Protection: "staging", AccessLevel: "approval"}
	require.NoError(t, f.db.Create(&env).Error)
	in := delivery.ApprovalAction{TeamID: f.teamID, SubjectID: uuid.MustParse(env.ID), Action: "policy", Publisher: publisher.UserID, Reviewer: reviewer.UserID}
	submit := func(actor Actor, key string, action delivery.ApprovalAction, want error) operation.Operation {
		t.Helper()
		op, err := f.service.PromotionApproval(ctx, actor, key, action)
		require.ErrorIs(t, err, want)
		return op
	}
	denied := submit(publisher, "denied", in, delivery.ErrProtected)
	require.Equal(t, operation.StatusFailed, denied.Status)
	require.Equal(t, "APPROVAL_DENIED", denied.ErrorCode)
	require.Equal(t, denied.ID, submit(publisher, "denied", in, delivery.ErrProtected).ID)
	granted := submit(f.admin, "grant", in, nil)
	require.Equal(t, operation.StatusSucceeded, granted.Status)
	require.Equal(t, granted.ID, submit(f.admin, "grant", in, nil).ID)
	stale := submit(f.admin, "stale", in, delivery.ErrConflict)
	require.Equal(t, stale.ID, submit(f.admin, "stale", in, delivery.ErrConflict).ID)
	disable := delivery.ApprovalAction{TeamID: f.teamID, SubjectID: in.SubjectID, Action: "policy", Version: 1}
	submit(f.admin, "grant", disable, persistence.ErrOperationIdempotencyConflict)
	submit(f.admin, "disable", disable, nil)
	require.Equal(t, granted.ID, submit(f.admin, "grant", in, nil).ID)
	policy, err := f.repo.ApprovalPolicy(ctx, f.teamID, in.SubjectID)
	require.NoError(t, err)
	require.Equal(t, 2, policy.Version)
	require.Equal(t, uuid.Nil, policy.Publisher)
	require.Equal(t, uuid.Nil, policy.Reviewer)
	require.EqualValues(t, 4, commandTableCount(t, f.db, "operations"))
	require.Zero(t, commandTableCount(t, f.db, "outbox_messages"))
}
