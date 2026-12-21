package projectci

import (
	"context"
	"errors"
	"time"

	"rock/internal/controlplane/verification"
)

type VerificationStore interface {
	ClaimVerification(context.Context, time.Time) (verification.Record, error)
	LoadVerificationInput(context.Context) (Input, error)
	VerificationAllowed(context.Context, verification.Record, time.Time) bool
	FinishVerification(context.Context, verification.Record, time.Time) error
}

type VerificationResult struct {
	WorkflowUID, Status, Reason, Step string
}

func (r VerificationResult) validFor(v verification.Record) bool {
	if r.WorkflowUID == "" || len(r.WorkflowUID) > 64 || v.WorkflowUID != "" && r.WorkflowUID != v.WorkflowUID {
		return false
	}
	switch r.Status {
	case "running", "failed", "inconclusive":
		return true
	case "passed":
		return r.Step == "Succeeded" && r.Reason == ""
	}
	return false
}

type VerificationExecutor interface {
	EnsureVerification(context.Context, Input, verification.Record) (VerificationResult, error)
}

type VerificationController struct {
	Store  VerificationStore
	Client VerificationExecutor
}

func (c VerificationController) Run(ctx context.Context) {
	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()
	for ctx.Err() == nil {
		for i := 0; i < 10; i++ {
			if c.Once(ctx) != nil {
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (c VerificationController) Once(ctx context.Context) error {
	now := time.Now().UTC()
	v, err := c.Store.ClaimVerification(ctx, now)
	if err != nil {
		return err
	}
	work, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	switch {
	case now.Sub(v.CreatedAt) > 15*time.Minute:
		v.Status, v.Reason = "inconclusive", "VERIFY_TIMEOUT"
	case !c.Store.VerificationAllowed(work, v, now):
		v.Status, v.Reason = "inconclusive", "ACCESS_CHANGED"
	default:
		in, err := c.Store.LoadVerificationInput(work)
		defer clear(in.Token)
		if err != nil || !in.Run.Configuration.Enabled || in.Run.Configuration.PlatformVersion != v.PlatformVersion {
			v.Status, v.Reason = "inconclusive", "ACCESS_CHANGED"
		} else {
			result, err := c.Client.EnsureVerification(work, in, v)
			switch {
			case errors.Is(err, ErrRemote), errors.Is(err, ErrConflict):
				v.Reason = "ARGO_UNAVAILABLE"
			case err != nil || !result.validFor(v):
				v.Status, v.Reason = "inconclusive", "ARGO_REJECTED"
			default:
				v.WorkflowUID, v.Status, v.Reason, v.Step = result.WorkflowUID, result.Status, result.Reason, result.Step
			}
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return c.Store.FinishVerification(ctx, v, time.Now().UTC())
}
