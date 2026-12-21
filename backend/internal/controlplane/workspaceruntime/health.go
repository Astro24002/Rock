package workspaceruntime

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/google/uuid"
	"rock/internal/controlplane/devenvironment"
	"rock/internal/controlplane/workspace"
)

const HealthInterval = 30 * time.Second

type HealthStore interface {
	ListReadyWorkspaces(context.Context) ([]workspace.Workspace, error)
	FindWorkspace(context.Context, uuid.UUID) (workspace.Workspace, error)
	FindDevelopmentEnvironmentVersion(context.Context, uuid.UUID) (devenvironment.Version, error)
	SaveWorkspaceHealth(context.Context, workspace.Workspace, workspace.Runtime, time.Time) error
	WithWorkspaceExecutionLock(context.Context, uuid.UUID, func() error) error
}

// ReconcileHealth observes existing resources; it never restarts or replaces them.
func (d *Docker) ReconcileHealth(ctx context.Context, store HealthStore) error {
	return reconcileWorkspaceHealth(ctx, store, "docker", d.namespace, d.CheckHealth)
}

func reconcileWorkspaceHealth(ctx context.Context, store HealthStore, backend, namespace string, checkHealth func(context.Context, Input) workspace.Runtime) error {
	values, err := store.ListReadyWorkspaces(ctx)
	if err != nil {
		return err
	}
	checkedAt := func(w workspace.Workspace) time.Time {
		if w.Runtime.Health != nil && w.Runtime.Health.CheckedAt != nil {
			return *w.Runtime.Health.CheckedAt
		}
		return time.Time{}
	}
	recent := func(w workspace.Workspace) bool {
		age := time.Since(checkedAt(w))
		return age >= 0 && age < HealthInterval
	}
	sort.SliceStable(values, func(i, j int) bool { return checkedAt(values[i]).Before(checkedAt(values[j])) })
	var failures []error
	for _, value := range values {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if value.Runtime.Backend != backend || value.Runtime.OwnershipNamespace() != namespace || recent(value) {
			continue
		}
		check, cancel := context.WithTimeout(ctx, 12*time.Second)
		err := store.WithWorkspaceExecutionLock(check, value.ID, func() error {
			w, err := store.FindWorkspace(check, value.ID)
			if err != nil {
				return err
			}
			if w.Status != workspace.StatusReady || w.Runtime.Backend != backend || w.Runtime.OwnershipNamespace() != namespace || recent(w) {
				return nil
			}
			cfg := devenvironment.Configuration{ImageReference: w.ImageReference}
			if w.EnvironmentVersionID != nil {
				version, err := store.FindDevelopmentEnvironmentVersion(check, *w.EnvironmentVersionID)
				if err != nil {
					return err
				}
				cfg = version.Configuration
			}
			probe, stop := context.WithTimeout(check, 8*time.Second)
			result := checkHealth(probe, Input{Workspace: w, Configuration: cfg})
			stop()
			return store.SaveWorkspaceHealth(check, w, result, time.Now().UTC())
		})
		cancel()
		if err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

func (d *Docker) CheckHealth(ctx context.Context, in Input) workspace.Runtime {
	value := in.Workspace.Runtime
	now := time.Now().UTC()
	value.Health = &workspace.Health{Status: "unknown", CheckedAt: &now, ErrorCode: "WORKSPACE_HEALTH_CHECK_FAILED"}
	value.IDEReady, value.SSHReady = false, false
	fail := func(code string) workspace.Runtime {
		value.Health.ErrorCode = code
		return value
	}
	if in.Configuration.ImageReference != in.Workspace.ImageReference || in.Configuration.Normalize() != nil {
		return fail("WORKSPACE_RESOURCE_CONFLICT")
	}
	state, err := d.inspect(ctx, in.Workspace.Name, in.Workspace)
	if isDockerStatus(err, 404) {
		value.Health.Status = "degraded"
		return fail("WORKSPACE_INSTANCE_MISSING")
	}
	if err != nil {
		var failure *Failure
		if errors.As(err, &failure) {
			return fail(failure.Code)
		}
		return fail("WORKSPACE_DOCKER_UNAVAILABLE")
	}
	if state.ID != value.InstanceID || value.Backend != "docker" {
		return fail("WORKSPACE_RESOURCE_CONFLICT")
	}
	volume := "rock-ws-" + in.Workspace.ID.String()
	mounted := false
	for _, mount := range state.Mounts {
		if mount.Type == "volume" && mount.Name == volume && mount.Destination == "/workspace" {
			mounted = true
		}
	}
	if !mounted {
		return fail("WORKSPACE_RESOURCE_CONFLICT")
	}
	if !state.State.Running {
		value.Health.Status = "degraded"
		return fail("WORKSPACE_INSTANCE_STOPPED")
	}
	value.IDEReady, value.SSHReady, err = d.probeOnce(ctx, state.ID, in)
	if err != nil {
		return fail("WORKSPACE_HEALTH_CHECK_FAILED")
	}
	value.Health.Status, value.Health.ErrorCode = "degraded", "WORKSPACE_SERVICES_UNHEALTHY"
	switch {
	case value.IDEReady && value.SSHReady:
		value.Health.Status, value.Health.ErrorCode = "healthy", ""
	case value.SSHReady:
		value.Health.ErrorCode = "WORKSPACE_IDE_UNHEALTHY"
	case value.IDEReady:
		value.Health.ErrorCode = "WORKSPACE_SSH_UNHEALTHY"
	}
	return value
}
