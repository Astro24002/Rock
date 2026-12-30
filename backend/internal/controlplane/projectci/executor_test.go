package projectci

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/verification"
)

type testBuild struct {
	calls    []string
	observed Result
	err      error
}

func (b *testBuild) Ensure(context.Context, Input) (Result, error) {
	b.calls = append(b.calls, "ensure")
	return Result{Status: "running", WorkflowUID: "original"}, nil
}

func (b *testBuild) Observe(context.Context, Input) (Result, error) {
	b.calls = append(b.calls, "observe")
	return b.observed, b.err
}

func (b *testBuild) Cancel(_ context.Context, in Input) (Result, error) {
	b.calls = append(b.calls, "cancel:"+in.Run.WorkflowUID)
	return Result{Status: "canceled", WorkflowUID: in.Run.WorkflowUID}, nil
}

func TestBuildExecutorLifecycle(t *testing.T) {
	store, client := &controllerStore{}, &testBuild{}
	c := Controller{Store: store, Client: client}
	next := func() {
		store.in.Run.Result = store.result
		store.in.Token = []byte("token")
		require.NoError(t, c.Once(context.Background()))
		require.Equal(t, make([]byte, 5), store.in.Token)
		require.Equal(t, "original", store.result.WorkflowUID)
	}
	next()
	client.err = ErrRemote
	next()
	require.Equal(t, "running", store.result.Status)
	require.Equal(t, "ARGO_UNAVAILABLE", store.result.ErrorCode)
	client.err = nil
	client.observed = Result{Status: "running", WorkflowUID: "original"}
	next()
	require.Empty(t, store.result.ErrorCode)
	store.in.Run.CancelRequested = true
	client.observed.WorkflowUID = "replacement"
	next()
	require.Equal(t, "running", store.result.Status)
	client.observed.WorkflowUID = "original"
	next()
	require.Equal(t, "canceled", store.result.Status)
	require.Equal(t, []string{"ensure", "observe", "observe", "observe", "observe", "cancel:original"}, client.calls)
}

func TestInputReadFailurePreservesPinnedExecution(t *testing.T) {
	store := &controllerStore{err: context.DeadlineExceeded, result: Result{Status: "running", WorkflowUID: "original", ContextPending: true}}
	c := Controller{Store: store}
	require.ErrorIs(t, c.Once(t.Context()), context.DeadlineExceeded)
	require.Equal(t, "original", store.result.WorkflowUID)
	require.True(t, store.result.ContextPending)
	require.Zero(t, store.next)
}

type verificationFixture struct {
	v      verification.Record
	in     Input
	result VerificationResult
	err    error
	calls  int
}

func (f *verificationFixture) ClaimVerification(context.Context, time.Time) (verification.Record, error) {
	return f.v, nil
}
func (f *verificationFixture) LoadVerificationInput(context.Context) (Input, error) { return f.in, nil }
func (f *verificationFixture) VerificationAllowed(context.Context, verification.Record, time.Time) bool {
	return true
}
func (f *verificationFixture) FinishVerification(_ context.Context, v verification.Record, _ time.Time) error {
	f.v = v
	return nil
}
func (f *verificationFixture) EnsureVerification(_ context.Context, _ Input, v verification.Record) (VerificationResult, error) {
	f.calls++
	v.TeamID, v.PlanHash = "other", "other"
	return f.result, f.err
}

func TestVerificationExecutorEvidence(t *testing.T) {
	for _, tc := range []struct{ name, uid, step, status, reason string }{
		{"matched", "original", "Succeeded", "passed", ""},
		{"replacement", "other", "Succeeded", "inconclusive", "ARGO_REJECTED"},
		{"missing UID", "", "Succeeded", "inconclusive", "ARGO_REJECTED"},
		{"missing step", "original", "", "inconclusive", "ARGO_REJECTED"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &verificationFixture{v: verification.Record{TeamID: "team", PlanHash: "hash", WorkflowUID: "original", Status: "running", CreatedAt: time.Now(), PlatformVersion: 1}, err: ErrRemote}
			f.in.Run.Configuration = Config{Enabled: true, PlatformVersion: 1}
			c := VerificationController{Store: f, Client: f}
			next := func() {
				f.in.Token = []byte("token")
				require.NoError(t, c.Once(context.Background()))
				require.Equal(t, make([]byte, 5), f.in.Token)
				require.Equal(t, "original", f.v.WorkflowUID)
				require.Equal(t, "team", f.v.TeamID)
				require.Equal(t, "hash", f.v.PlanHash)
			}
			next()
			require.Equal(t, "running", f.v.Status)
			require.Equal(t, "ARGO_UNAVAILABLE", f.v.Reason)
			f.err = nil
			f.result = VerificationResult{Status: "passed", WorkflowUID: tc.uid, Step: tc.step}
			next()
			require.Equal(t, tc.status, f.v.Status)
			require.Equal(t, tc.reason, f.v.Reason)
			f.in.Run.Configuration.PlatformVersion++
			next()
			require.Equal(t, "ACCESS_CHANGED", f.v.Reason)
			require.Equal(t, 2, f.calls)
		})
	}
}
