package workspaceruntime

import (
	"context"
	"net/http"

	"rock/internal/controlplane/devenvironment"
	"rock/internal/controlplane/workspace"
)

// ResolveAddress obtains the current Pod address only after checking the
// recorded resource identities. It never allocates or modifies resources.
func (k *Kubernetes) ResolveAddress(ctx context.Context, w workspace.Workspace, cfg devenvironment.Configuration) (string, error) {
	return k.resolveAddress(ctx, w, cfg, false)
}

func (k *Kubernetes) ResolveSSHAddress(ctx context.Context, w workspace.Workspace, cfg devenvironment.Configuration) (string, error) {
	return k.resolveAddress(ctx, w, cfg, true)
}

func (k *Kubernetes) resolveAddress(ctx context.Context, w workspace.Workspace, cfg devenvironment.Configuration, sshAccess bool) (string, error) {
	value := w.Runtime
	if w.Status != workspace.StatusReady || value.Backend != "kubernetes" || value.InstanceID == "" || value.VolumeUID == "" ||
		value.NetworkPolicyUID == "" || value.Namespace != k.Storage.Config.Namespace || value.GatewayNamespace != value.Namespace ||
		(sshAccess && !value.SSHReady) || (!sshAccess && !value.IDEReady) || cfg.Normalize() != nil || cfg.ImageReference != w.ImageReference {
		return "", Fail("WORKSPACE_RESOURCE_CONFLICT")
	}
	client, err := k.client()
	if err != nil {
		return "", err
	}
	defer client.CloseIdleConnections()
	if _, err := k.ensurePolicy(ctx, client, Input{Workspace: w, Configuration: cfg}); err != nil {
		return "", err
	}
	volume, err := k.Storage.EnsureVolume(ctx, k.Token, w)
	if err != nil {
		return "", err
	}
	if !volume.Bound {
		return "", Fail("WORKSPACE_VOLUME_NOT_BOUND")
	}
	pod, status, err := k.podRequest(ctx, client, http.MethodGet, volume.Name, nil)
	if err != nil {
		return "", err
	}
	if status != http.StatusOK || !k.ownsPod(pod, w) || pod.Metadata.DeletionTimestamp != nil ||
		pod.Status.Phase != "Running" || !podCondition(pod, "Initialized") || !podCondition(pod, "Ready") {
		return "", Fail("WORKSPACE_RESOURCE_CONFLICT")
	}
	if sshAccess {
		if err := k.checkSSHConfig(ctx, client, w, pod, cfg); err != nil {
			return "", err
		}
	}
	ip, ok := k.Network.podAddress(pod.Status.PodIP)
	if !ok {
		return "", Fail("WORKSPACE_POD_ADDRESS_INVALID")
	}
	return ip, nil
}

func (p PlatformKubernetes) ResolveSSHAddress(ctx context.Context, w workspace.Workspace, cfg devenvironment.Configuration) (string, error) {
	provider, err := p.provider()
	if err != nil {
		return "", err
	}
	defer clear(provider.Token)
	return provider.ResolveSSHAddress(ctx, w, cfg)
}

func (p PlatformKubernetes) ResolveAddress(ctx context.Context, w workspace.Workspace, cfg devenvironment.Configuration) (string, error) {
	provider, err := p.provider()
	if err != nil {
		return "", err
	}
	defer clear(provider.Token)
	return provider.ResolveAddress(ctx, w, cfg)
}
