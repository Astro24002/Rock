package workspaceruntime

import (
	"context"

	"rock/internal/controlplane/workspace"
)

// RuntimeRouter selects the platform default for new Workspaces and their
// persisted backend for every later operation.
type RuntimeRouter struct {
	DefaultBackend string
	Docker         Provider
	Kubernetes     Provider
}

func (r RuntimeRouter) provider(w workspace.Workspace) (Provider, error) {
	backend := w.Runtime.Backend
	if backend == "" {
		switch {
		case w.Runtime.VolumeUID != "":
			backend = "kubernetes"
		case w.Runtime.InstanceID != "" || w.Runtime.VolumeName != "" || w.Runtime.OwnershipNamespace() != "":
			backend = "docker"
		default:
			backend = r.DefaultBackend
		}
	}
	switch backend {
	case "", "docker":
		if r.Docker != nil {
			return r.Docker, nil
		}
	case "kubernetes":
		if r.Kubernetes != nil {
			return r.Kubernetes, nil
		}
	}
	return nil, Fail("WORKSPACE_RUNTIME_UNAVAILABLE")
}

func (r RuntimeRouter) Provision(ctx context.Context, in Input, observe func(workspace.Runtime) error) (workspace.Runtime, error) {
	provider, err := r.provider(in.Workspace)
	if err != nil {
		return in.Workspace.Runtime, err
	}
	return provider.Provision(ctx, in, observe)
}

func (r RuntimeRouter) ChangeLifecycle(ctx context.Context, in Input, action workspace.Action, observe func(workspace.Runtime) error) (workspace.Runtime, error) {
	provider, err := r.provider(in.Workspace)
	if err != nil {
		return in.Workspace.Runtime, err
	}
	lifecycle, ok := provider.(LifecycleProvider)
	if !ok {
		return in.Workspace.Runtime, Fail("WORKSPACE_LIFECYCLE_UNSUPPORTED")
	}
	return lifecycle.ChangeLifecycle(ctx, in, action, observe)
}
