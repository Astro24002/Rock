package workspaceruntime

import (
	"context"
	"errors"
	"net/http"
	"time"

	"rock/internal/controlplane/workspace"
)

func (k *Kubernetes) ReconcileHealth(ctx context.Context, store HealthStore) error {
	return reconcileWorkspaceHealth(ctx, store, "kubernetes", k.Storage.Config.Namespace, k.CheckHealth)
}

// CheckHealth only examines previously recorded resources. The identity checks
// also prevent the allocator helpers from creating resources during observation.
func (k *Kubernetes) CheckHealth(ctx context.Context, in Input) workspace.Runtime {
	value := in.Workspace.Runtime
	now := time.Now().UTC()
	value.Health = &workspace.Health{Status: "unknown", CheckedAt: &now, ErrorCode: "WORKSPACE_HEALTH_CHECK_FAILED"}
	value.IDEReady, value.SSHReady = false, false
	fail := func(err error) workspace.Runtime {
		var failure *Failure
		if errors.As(err, &failure) {
			value.Health.ErrorCode = failure.Code
		}
		return value
	}
	if value.Backend != "kubernetes" || value.InstanceID == "" || value.VolumeUID == "" || value.NetworkPolicyUID == "" ||
		in.Configuration.Normalize() != nil || in.Configuration.ImageReference != in.Workspace.ImageReference {
		return fail(Fail("WORKSPACE_RESOURCE_CONFLICT"))
	}
	if _, err := k.Storage.desiredClaim(in.Workspace); err != nil {
		return fail(err)
	}
	client, err := k.client()
	if err != nil {
		return fail(err)
	}
	defer client.CloseIdleConnections()
	if _, err := k.ensurePolicy(ctx, client, in); err != nil {
		return fail(err)
	}
	volume, err := k.Storage.EnsureVolume(ctx, k.Token, in.Workspace)
	if err != nil {
		return fail(err)
	}
	if !volume.Bound {
		value.Health.Status = "degraded"
		return fail(Fail("WORKSPACE_VOLUME_NOT_BOUND"))
	}
	pod, status, err := k.podRequest(ctx, client, http.MethodGet, volume.Name, nil)
	if err != nil {
		return fail(err)
	}
	if status == http.StatusNotFound {
		value.Health.Status = "degraded"
		return fail(Fail("WORKSPACE_INSTANCE_MISSING"))
	}
	if status != http.StatusOK || !k.ownsPod(pod, in.Workspace) {
		return fail(Fail("WORKSPACE_RESOURCE_CONFLICT"))
	}
	if pod.Metadata.DeletionTimestamp != nil || pod.Status.Phase != "Running" || !podCondition(pod, "Initialized") || !podCondition(pod, "Ready") {
		value.Health.Status = "degraded"
		return fail(Fail("WORKSPACE_INSTANCE_STOPPED"))
	}
	value.IDEReady, value.SSHReady = k.probePod(ctx, pod, in)
	if in.Configuration.SSHUser != "" && k.checkSSHConfig(ctx, client, in.Workspace, pod, in.Configuration) != nil {
		value.SSHReady = false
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
