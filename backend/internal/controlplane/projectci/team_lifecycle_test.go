package projectci

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTeamLifecycleObserveOnly(t *testing.T) {
	client := &testBuild{observed: Result{Status: "running", WorkflowUID: "pinned"}}
	c := Controller{Client: client}
	in := Input{CanDispatch: func(context.Context) bool { return false }}
	_, err := c.reconcile(t.Context(), in)
	require.ErrorIs(t, err, ErrNoWork)
	in.Run.WorkflowUID, in.Run.CancelRequested = "pinned", true
	result, err := c.reconcile(t.Context(), in)
	require.NoError(t, err)
	require.Equal(t, client.observed, result)
	require.Equal(t, []string{"observe"}, client.calls)
}
