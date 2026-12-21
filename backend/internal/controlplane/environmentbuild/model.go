package environmentbuild

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"rock/internal/controlplane/devenvironment"
)

var ErrNoWork = errors.New("no environment build work")
var ErrLeaseLost = errors.New("environment build lease lost")
var ErrInProgress = errors.New("environment build already in progress")

type Build struct {
	PublishCredentialID *uuid.UUID `json:"publish_credential_id,omitempty"`
	RegistryPrefix      string     `json:"registry_prefix,omitempty"`
	ID                  uuid.UUID  `json:"id"`
	EnvironmentID       uuid.UUID  `json:"environment_id"`
	SourceVersionID     uuid.UUID  `json:"source_version_id"`
	VersionID           uuid.UUID  `json:"version_id"`
	Name                string     `json:"name"`
	Script              string     `json:"script"`
	RequestedByUserID   uuid.UUID  `json:"requested_by_user_id"`
	Status              string     `json:"status"`
	Phase               string     `json:"phase"`
	ImageReference      string     `json:"image_reference,omitempty"`
	ErrorCode           string     `json:"error_code,omitempty"`
	CreatedAt           time.Time  `json:"created_at"`
	UpdatedAt           time.Time  `json:"updated_at"`
}

// The registry prefix is configured by the operator, never by a build command.
func ValidRegistryPrefix(value string) bool {
	return len(value) <= 512 && regexp.MustCompile(`^(?:localhost|[a-z0-9]+(?:[.-][a-z0-9]+)+)(?::[0-9]{1,5})?/[a-z0-9]+(?:[._-][a-z0-9]+)*(?:/[a-z0-9]+(?:[._-][a-z0-9]+)*)*$`).MatchString(value)
}

func ValidScript(script string) bool {
	return strings.TrimSpace(script) != "" && len(script) <= 16384 && !strings.ContainsRune(script, 0)
}

type Input struct {
	Claim  Claim `json:"-"`
	Build  Build
	Source devenvironment.Version
}
type Claim struct{ MessageID, Token, BuildID uuid.UUID }
type Failure struct{ Code string }

func (e *Failure) Error() string { return e.Code }
func Fail(code string) error     { return &Failure{Code: code} }

type Store interface {
	ClaimEnvironmentBuild(context.Context, time.Time, time.Duration) (Claim, error)
	LoadEnvironmentBuild(context.Context, Claim) (Input, error)
	RenewEnvironmentBuild(context.Context, Claim, time.Time, time.Duration) error
	ObserveEnvironmentBuild(context.Context, Claim, string, string, time.Time) error
	FinishEnvironmentBuild(context.Context, Claim, string, string, time.Time) error
	WithWorkspaceExecutionLock(context.Context, uuid.UUID, func() error) error
}
type Provider interface {
	BuildEnvironment(context.Context, Input, func(string) error) (string, error)
}
type Worker struct {
	Store    Store
	Provider Provider
	Lease    time.Duration
}

func (w Worker) RunOnce(ctx context.Context) error {
	lease := w.Lease
	if lease == 0 {
		lease = 90 * time.Second
	}
	if lease < 3*time.Second {
		return errors.New("environment build lease too short")
	}
	c, err := w.Store.ClaimEnvironmentBuild(ctx, time.Now().UTC(), lease)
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
				err := w.Store.RenewEnvironmentBuild(renew, c, time.Now().UTC(), lease)
				stop()
				if err != nil {
					cancel()
					return
				}
			}
		}
	}()
	defer func() { cancel(); <-done }()
	return w.Store.WithWorkspaceExecutionLock(run, c.BuildID, func() error {
		if err := w.Store.RenewEnvironmentBuild(run, c, time.Now().UTC(), lease); err != nil {
			return err
		}
		in, err := w.Store.LoadEnvironmentBuild(run, c)
		image := ""
		if err != nil && in.Build.ID != uuid.Nil {
			var failure *Failure
			if cleaner, ok := w.Provider.(interface {
				CleanupBuild(context.Context, Input) error
			}); ok && errors.As(err, &failure) {
				cleanup, stop := context.WithTimeout(run, 25*time.Second)
				if cleanupErr := cleaner.CleanupBuild(cleanup, in); cleanupErr != nil {
					err = Fail("ENVIRONMENT_BUILD_CLEANUP_FAILED")
				}
				stop()
			}
		}
		if err == nil {
			in.Claim = c
			build, stop := context.WithTimeout(run, 15*time.Minute)
			image, err = w.Provider.BuildEnvironment(build, in, func(phase string) error {
				return w.Store.ObserveEnvironmentBuild(build, c, phase, "", time.Now().UTC())
			})
			if build.Err() != nil && run.Err() == nil {
				err = Fail("ENVIRONMENT_BUILD_TIMEOUT")
			}
			stop()
		}
		if run.Err() != nil {
			return run.Err()
		}
		code := ""
		if err != nil {
			var failure *Failure
			if !errors.As(err, &failure) {
				return err
			}
			code = failure.Code
		}
		if code == "" && !devenvironment.ValidImageReference(image) {
			code = "ENVIRONMENT_BUILD_OUTPUT_INVALID"
		}
		cancel()
		<-done
		return w.Store.FinishEnvironmentBuild(ctx, c, image, code, time.Now().UTC())
	})
}
