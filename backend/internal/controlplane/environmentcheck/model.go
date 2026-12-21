package environmentcheck

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"rock/internal/controlplane/devenvironment"
)

var ErrNoWork = errors.New("no environment check work")
var ErrLeaseLost = errors.New("environment check lease lost")
var ErrInProgress = errors.New("environment version check already in progress")

type Result struct {
	ImageReady   bool `json:"image_ready"`
	ToolsReady   bool `json:"tools_ready"`
	IDEReady     bool `json:"ide_ready"`
	SSHReady     bool `json:"ssh_ready"`
	SSHUserReady bool `json:"ssh_user_ready"`
	AIToolsReady bool `json:"ai_tools_ready"`
	CleanupReady bool `json:"cleanup_ready"`
}

func (r Result) Passed() bool {
	return r.ImageReady && r.ToolsReady && r.IDEReady && r.SSHReady && r.SSHUserReady && r.AIToolsReady && r.CleanupReady
}

type Check struct {
	ID                uuid.UUID `json:"id"`
	VersionID         uuid.UUID `json:"version_id"`
	RequestedByUserID uuid.UUID `json:"requested_by_user_id"`
	ImageReference    string    `json:"image_reference"`
	Status            string    `json:"status"`
	Phase             string    `json:"phase"`
	ErrorCode         string    `json:"error_code,omitempty"`
	Result            Result    `json:"result"`
	CreatedAt         time.Time `json:"created_at"`
	UpdatedAt         time.Time `json:"updated_at"`
}
type Claim struct{ MessageID, Token, CheckID uuid.UUID }
type Input struct {
	Claim     Claim `json:"-"`
	Check     Check
	Version   devenvironment.Version
	AttemptID uuid.UUID
}
type Failure struct{ Code string }

func (e *Failure) Error() string { return e.Code }
func Fail(code string) error     { return &Failure{Code: code} }

type Store interface {
	ClaimEnvironmentCheck(context.Context, time.Time, time.Duration) (Claim, error)
	LoadEnvironmentCheck(context.Context, Claim) (Input, error)
	RenewEnvironmentCheck(context.Context, Claim, time.Time, time.Duration) error
	ObserveEnvironmentCheck(context.Context, Claim, string, Result, time.Time) error
	FinishEnvironmentCheck(context.Context, Claim, Result, string, time.Time) error
}
type Provider interface {
	CheckEnvironment(context.Context, Input, func(string, Result) error) (Result, error)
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
		return errors.New("environment check lease must be at least three seconds")
	}
	claim, err := w.Store.ClaimEnvironmentCheck(ctx, time.Now().UTC(), lease)
	if err != nil {
		return err
	}
	run, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(lease / 3)
		defer ticker.Stop()
		for {
			select {
			case <-run.Done():
				return
			case <-ticker.C:
				renew, stop := context.WithTimeout(run, lease/3)
				err := w.Store.RenewEnvironmentCheck(renew, claim, time.Now().UTC(), lease)
				stop()
				if err != nil {
					cancel()
					return
				}
			}
		}
	}()
	defer func() { cancel(); <-done }()
	execute := func() error {
		if err := w.Store.RenewEnvironmentCheck(run, claim, time.Now().UTC(), lease); err != nil {
			return err
		}
		in, err := w.Store.LoadEnvironmentCheck(run, claim)
		var result Result
		if err != nil {
			var failure *Failure
			if errors.As(err, &failure) && in.Check.ID != uuid.Nil {
				if cleaner, ok := w.Provider.(interface {
					CleanupEnvironment(context.Context, Input) error
				}); ok {
					cleanup, stop := context.WithTimeout(run, 25*time.Second)
					cleanupErr := cleaner.CleanupEnvironment(cleanup, in)
					stop()
					if cleanupErr != nil {
						err = Fail("ENVIRONMENT_CHECK_CLEANUP_FAILED")
					} else {
						result.CleanupReady = true
					}
				}
			}
		}
		if err == nil {
			in.Claim = claim
			in.AttemptID = claim.Token
			check, stop := context.WithTimeout(run, 5*time.Minute)
			result, err = w.Provider.CheckEnvironment(check, in, func(phase string, value Result) error {
				return w.Store.ObserveEnvironmentCheck(check, claim, phase, value, time.Now().UTC())
			})
			if check.Err() != nil && run.Err() == nil {
				err = Fail("ENVIRONMENT_CHECK_TIMEOUT")
			}
			stop()
		}
		if run.Err() != nil {
			return run.Err()
		}
		if err == nil && !result.Passed() {
			err = Fail("ENVIRONMENT_CHECK_INCOMPLETE")
		}
		code := ""
		if err != nil {
			var failure *Failure
			if !errors.As(err, &failure) {
				return err
			}
			code = failure.Code
		}
		cancel()
		<-done
		return w.Store.FinishEnvironmentCheck(ctx, claim, result, code, time.Now().UTC())
	}
	if locker, ok := w.Store.(interface {
		WithWorkspaceExecutionLock(context.Context, uuid.UUID, func() error) error
	}); ok {
		return locker.WithWorkspaceExecutionLock(run, claim.CheckID, execute)
	}
	return execute()
}
