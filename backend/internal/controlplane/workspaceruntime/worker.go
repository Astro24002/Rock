package workspaceruntime

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/google/uuid"
	"rock/internal/controlplane/devenvironment"
	"rock/internal/controlplane/workspace"
)

var ErrNoWork = errors.New("no workspace runtime work")
var ErrLeaseLost = errors.New("workspace runtime lease lost")

type Claim struct {
	MessageID   uuid.UUID
	Token       uuid.UUID
	WorkspaceID uuid.UUID
	Action      workspace.Action
}

type Input struct {
	Workspace     workspace.Workspace
	RepositoryURL string
	Configuration devenvironment.Configuration
	AttemptID     uuid.UUID
	Claim         Claim `json:"-"`
}

type Failure struct{ Code string }

func (e *Failure) Error() string { return e.Code }
func Fail(code string) error     { return &Failure{Code: code} }

type Store interface {
	ClaimWorkspaceRuntime(context.Context, time.Time, time.Duration) (Claim, error)
	LoadWorkspaceRuntime(context.Context, Claim) (Input, error)
	RenewWorkspaceRuntime(context.Context, Claim, time.Time, time.Duration) error
	ObserveWorkspaceRuntime(context.Context, Claim, workspace.Runtime, time.Time) error
	FinishWorkspaceRuntime(context.Context, Claim, workspace.Runtime, string, time.Time) error
}

type Provider interface {
	Provision(context.Context, Input, func(workspace.Runtime) error) (workspace.Runtime, error)
}

type LifecycleProvider interface {
	ChangeLifecycle(context.Context, Input, workspace.Action, func(workspace.Runtime) error) (workspace.Runtime, error)
}
type executionLocker interface {
	WithWorkspaceRuntimeLock(context.Context, Claim, func() error) error
}

type Worker struct {
	Store    Store
	Provider Provider
	Lease    time.Duration
}

func (w Worker) RunOnce(ctx context.Context) error {
	lease := w.Lease
	if lease <= 0 {
		lease = 90 * time.Second
	}
	if lease < 3*time.Second {
		return errors.New("workspace worker lease must be at least three seconds")
	}
	claim, err := w.Store.ClaimWorkspaceRuntime(ctx, time.Now().UTC(), lease)
	if err != nil {
		return err
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(lease / 3)
		defer ticker.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C:
				renewCtx, stop := context.WithTimeout(runCtx, lease/3)
				err := w.Store.RenewWorkspaceRuntime(renewCtx, claim, time.Now().UTC(), lease)
				stop()
				if err != nil {
					cancel()
					return
				}
			}
		}
	}()
	defer func() { cancel(); <-done }()
	run := func() error {
		input, err := w.Store.LoadWorkspaceRuntime(runCtx, claim)
		observed := input.Workspace.Runtime
		if err != nil {
			var failure *Failure
			if !errors.As(err, &failure) {
				return err
			}
		}
		if err == nil {
			input.AttemptID = claim.Token
			input.Claim = claim
			provisionCtx, stop := context.WithTimeout(runCtx, 10*time.Minute)
			defer stop()
			observe := func(value workspace.Runtime) error {
				return w.Store.ObserveWorkspaceRuntime(provisionCtx, claim, value, time.Now().UTC())
			}
			if claim.Action == workspace.ActionPause || claim.Action == workspace.ActionResume || claim.Action == workspace.ActionRecycle {
				if provider, ok := w.Provider.(LifecycleProvider); ok {
					observed, err = provider.ChangeLifecycle(provisionCtx, input, claim.Action, observe)
				} else {
					err = Fail("WORKSPACE_LIFECYCLE_UNSUPPORTED")
				}
			} else {
				observed, err = w.Provider.Provision(provisionCtx, input, observe)
			}
			if provisionCtx.Err() != nil && runCtx.Err() == nil {
				err = Fail("WORKSPACE_PROVISIONING_TIMEOUT")
			}
		}
		if err == nil && (claim.Action == "" || claim.Action == workspace.ActionCreate || claim.Action == workspace.ActionResume) && !(observed.CodeReady && observed.VolumeReady && observed.IDEReady && observed.SSHReady) {
			err = Fail("WORKSPACE_READINESS_INCOMPLETE")
		}
		// Shutdown and lease loss leave the event reclaimable instead of declaring a business failure.
		wasCancelled := runCtx.Err() != nil
		cancel()
		<-done
		if wasCancelled {
			return context.Canceled
		}
		code := ""
		if err != nil {
			var dockerErr *dockerFailure
			if errors.As(err, &dockerErr) {
				log.Printf("workspace runtime Docker request failed: method=%s path=%s status=%d", dockerErr.Method, dockerErr.Path, dockerErr.Status)
			}
			code = "WORKSPACE_PROVISIONING_FAILED"
			var failure *Failure
			if errors.As(err, &failure) {
				code = failure.Code
			}
		}
		return w.Store.FinishWorkspaceRuntime(ctx, claim, observed, code, time.Now().UTC())
	}
	if locker, ok := w.Store.(executionLocker); ok {
		return locker.WithWorkspaceRuntimeLock(runCtx, claim, run)
	}
	return run()
}
