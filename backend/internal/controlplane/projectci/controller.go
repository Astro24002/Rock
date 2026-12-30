package projectci

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"rock/internal/controlplane/task"
)

var ErrTransfer = errors.New("CI context transfer unavailable")

type Store interface {
	ClaimProjectCI(context.Context, time.Time) (Claim, error)
	LoadProjectCIInput(context.Context, uuid.UUID) (Input, error)
	ObserveProjectCI(context.Context, Claim, Result, time.Time, time.Time) error
}

type BuildExecutor interface {
	Ensure(context.Context, Input) (Result, error)
	Observe(context.Context, Input) (Result, error)
	Cancel(context.Context, Input) (Result, error)
}

type LogReader interface {
	Logs(context.Context, Input) (string, error)
}

type Controller struct {
	Dockerfile Native
	Store      Store
	Client     BuildExecutor
}

func (c *Controller) reconcile(ctx context.Context, in Input) (Result, error) {
	if in.Run.Configuration.Dockerfile != nil {
		return c.Dockerfile.Reconcile(ctx, in)
	}
	uid := in.Run.WorkflowUID
	if !in.Run.CancelRequested && uid == "" {
		if in.CanDispatch != nil && !in.CanDispatch(ctx) {
			return Result{}, ErrNoWork
		}
		return c.Client.Ensure(ctx, in)
	}
	result, err := c.Client.Observe(ctx, in)
	if errors.Is(err, ErrRemoteMissing) && uid == "" {
		return Result{Status: "canceled", Steps: []Step{}}, nil
	}
	if err != nil {
		return Result{}, err
	}
	if result.WorkflowUID == "" || uid != "" && uid != result.WorkflowUID {
		return Result{}, ErrRemote
	}
	if !in.Run.CancelRequested || (Run{Result: result}).Terminal() || in.CanDispatch != nil && !in.CanDispatch(ctx) {
		return result, nil
	}
	// Pin the observed identity even if the previous submit lost its response.
	in.Run.WorkflowUID = result.WorkflowUID
	stopped, err := c.Client.Cancel(ctx, in)
	if err == nil && stopped.WorkflowUID != result.WorkflowUID {
		return Result{}, ErrRemote
	}
	return stopped, err
}

func (c *Controller) Run(ctx context.Context, report task.Report) {
	task.Poll(ctx, 2*time.Second, 20, c.Once, report)
}

func (c *Controller) Once(ctx context.Context) error {
	claim, err := c.Store.ClaimProjectCI(ctx, time.Now().UTC())
	if err != nil {
		return err
	}
	workCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	in, err := c.Store.LoadProjectCIInput(workCtx, claim.RunID)
	defer clear(in.Token)
	if err != nil && in.Run.Status == "" {
		// Leave the lease to expire. An empty input cannot safely replace a
		// prior observation (in particular a previously pinned Workflow UID).
		return err
	}
	var result Result
	delay := 5 * time.Second
	if err == nil {
		result, err = c.reconcile(workCtx, in)
	}
	if errors.Is(err, ErrNoWork) {
		return err
	}
	if err == nil && result.ContextPending && in.Run.WorkflowUID == "" {
		delay = 0
	}
	if err != nil {
		result = in.Run.Result
		if result.Status == "" {
			result.Status = "pending"
		}
		if result.Steps == nil {
			result.Steps = []Step{}
		}
		result.ErrorCode = "ARGO_UNAVAILABLE"
		result.ErrorMessage = ""
		delay = 30 * time.Second
		if errors.Is(err, ErrTransfer) {
			result.ErrorCode = "CI_CONTEXT_UNAVAILABLE"
			result.ErrorMessage = "构建上下文上传失败，请检查 CI 对象存储。"
		}
		if errors.Is(err, ErrRemoteDenied) || errors.Is(err, ErrCredential) {
			result.ErrorCode = "CI_CREDENTIAL_UNAVAILABLE"
		}
		if errors.Is(err, ErrRemoteMissing) {
			result.ErrorCode = "CI_TEMPLATE_NOT_FOUND"
		}
		if errors.Is(err, ErrNotConfigured) {
			result.ErrorCode = "CI_NOT_CONFIGURED"
		}
		if errors.Is(err, ErrTemplateInvalid) {
			result.ErrorCode = "CI_TEMPLATE_INVALID"
			result.ErrorMessage = TemplateErrorMessage(err)
			if in.Run.WorkflowUID == "" {
				result.Status = "failed"
				now := time.Now().UTC()
				result.FinishedAt = &now
			}
		}
		if in.Run.Status == "pending" && (errors.Is(err, ErrCredential) || errors.Is(err, ErrNotConfigured) || errors.Is(err, ErrNotFound)) {
			result.Status = "failed"
			now := time.Now().UTC()
			result.FinishedAt = &now
		}
	}
	now := time.Now().UTC()
	return c.Store.ObserveProjectCI(ctx, claim, result, now.Add(delay), now)
}
