package workspaceruntime

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"strconv"
	"time"

	"rock/internal/controlplane/workspace"
)

// Kubernetes implements Workspace compute and volume lifecycle operations. The
// runtime worker must supply a dedicated, network-isolated development scope.
type Kubernetes struct {
	Storage             KubernetesStorage
	Network             KubernetesNetwork
	PreparationImage    string
	Token               []byte
	GitCredentials      GitCredentialSource
	RegistryCredentials WorkspaceRegistryCredentialSource
	ReadyTimeout        time.Duration
	pollInterval        time.Duration
	probe               func(context.Context, string, string) int
}

var _ Provider = (*Kubernetes)(nil)
var _ LifecycleProvider = (*Kubernetes)(nil)

func (k *Kubernetes) client() (*http.Client, error) {
	if len(bytes.TrimSpace(k.Token)) == 0 {
		return nil, Fail("WORKSPACE_KUBERNETES_UNAVAILABLE")
	}
	client, err := k.Storage.Config.Client()
	if err != nil {
		return nil, Fail("WORKSPACE_KUBERNETES_UNAVAILABLE")
	}
	return client, nil
}

func (k *Kubernetes) interval() time.Duration {
	if k.pollInterval > 0 {
		return k.pollInterval
	}
	return 2 * time.Second
}

func (k *Kubernetes) timeout() time.Duration {
	if k.ReadyTimeout > 0 {
		return k.ReadyTimeout
	}
	return 5 * time.Minute
}

func (k *Kubernetes) Provision(ctx context.Context, in Input, observe func(workspace.Runtime) error) (workspace.Runtime, error) {
	return k.start(ctx, in, false, observe)
}

func (k *Kubernetes) start(ctx context.Context, in Input, resume bool, observe func(workspace.Runtime) error) (workspace.Runtime, error) {
	value := in.Workspace.Runtime
	if _, err := k.Storage.desiredClaim(in.Workspace); err != nil {
		return value, err
	}
	if err := k.validateStart(&in); err != nil {
		return value, err
	}
	if err := k.Network.validate(k.Storage.Config.Namespace); err != nil {
		return value, err
	}
	if resume && (value.VolumeUID == "" || !value.CodeReady) {
		return value, Fail("WORKSPACE_VOLUME_MISSING")
	}
	client, err := k.client()
	if err != nil {
		return value, err
	}
	defer client.CloseIdleConnections()
	if err := k.checkBaselinePolicy(ctx, client); err != nil {
		return value, err
	}
	value.Backend, value.Namespace = "kubernetes", k.Storage.Config.Namespace
	value.Phase = "allocating_storage"
	value.IDEReady, value.SSHReady, value.ModelReady = false, false, false
	value.SSHKeyFingerprints = nil
	value.Health = nil
	if err := observe(value); err != nil {
		return value, err
	}
	volume, err := k.Storage.EnsureVolume(ctx, k.Token, in.Workspace)
	if err != nil {
		return value, err
	}
	value.VolumeName, value.VolumeUID, value.VolumeReady = volume.Name, volume.UID, volume.Bound
	value.Phase = "starting_environment"
	if err := observe(value); err != nil {
		return value, err
	}
	in.Workspace.Runtime = value
	policyUID, err := k.ensurePolicy(ctx, client, in)
	if err != nil {
		return value, err
	}
	value.NetworkPolicyUID = policyUID
	if err := observe(value); err != nil {
		return value, err
	}
	in.Workspace.Runtime = value
	name := value.VolumeName
	pod, status, err := k.podRequest(ctx, client, http.MethodGet, name, nil)
	if err != nil {
		return value, err
	}
	if status == http.StatusNotFound {
		if value.InstanceID != "" || (!resume && value.CodeReady && in.Workspace.RepositoryCredentialID == nil) {
			return value, Fail("WORKSPACE_INSTANCE_MISSING")
		}
		if !resume && in.Workspace.RepositoryCredentialID != nil {
			value, err = k.preparePrivateRepository(ctx, client, in, observe)
			if err != nil {
				return value, err
			}
			in.Workspace.Runtime = value
		}
	} else if status != http.StatusOK || !k.ownsPod(pod, in.Workspace) || pod.Metadata.DeletionTimestamp != nil ||
		(in.Workspace.RepositoryCredentialID != nil && !value.CodeReady) {
		return value, Fail("WORKSPACE_RESOURCE_CONFLICT")
	}
	if in.Configuration.RegistryCredentialID != nil {
		value, err = k.ensureRegistryCredential(ctx, client, in, observe)
		if err != nil {
			return value, err
		}
		in.Workspace.Runtime = value
	}
	if in.Configuration.SSHUser != "" {
		uid, err := k.ensureSSHConfig(ctx, client, in.Workspace, "", status == http.StatusNotFound)
		if err != nil {
			return value, err
		}
		value.SSHConfigUID = uid
		if err := observe(value); err != nil {
			return value, err
		}
		in.Workspace.Runtime = value
	}
	desired, err := k.desiredPod(in, resume)
	if err != nil {
		return value, err
	}
	if status == http.StatusNotFound {
		pod, status, err = k.podRequest(ctx, client, http.MethodPost, "", desired)
		if err != nil {
			return value, err
		}
		if status == http.StatusConflict {
			pod, status, err = k.podRequest(ctx, client, http.MethodGet, name, nil)
			if err != nil {
				return value, err
			}
		}
	}
	if status != http.StatusOK && status != http.StatusCreated {
		return value, Fail("WORKSPACE_POD_REQUEST_FAILED")
	}
	if !k.ownsPod(pod, in.Workspace) || !matchesPodSpec(pod, desired) || pod.Metadata.DeletionTimestamp != nil {
		return value, Fail("WORKSPACE_RESOURCE_CONFLICT")
	}
	value.InstanceID = pod.Metadata.UID
	if err := observe(value); err != nil {
		return value, err
	}
	in.Workspace.Runtime = value
	return k.waitReady(ctx, client, in, desired, observe)
}

func podCondition(pod kubePod, kind string) bool {
	for _, condition := range pod.Status.Conditions {
		if condition.Type == kind {
			return condition.Status == "True"
		}
	}
	return false
}

func (k *Kubernetes) probePod(ctx context.Context, pod kubePod, in Input) (bool, bool) {
	ip, ok := k.Network.podAddress(pod.Status.PodIP)
	if !ok {
		return false, false
	}
	ide := "http://" + net.JoinHostPort(ip, strconv.Itoa(in.Configuration.IDEPort)) + in.Configuration.HealthcheckPath
	ssh := net.JoinHostPort(ip, strconv.Itoa(in.Configuration.SSHPort))
	probe := k.probe
	if probe == nil {
		probe = ProbeServices
	}
	result := probe(ctx, ide, ssh)
	return result&1 == 0, result&2 == 0
}

func (k *Kubernetes) waitReady(ctx context.Context, client *http.Client, in Input, desired kubePod, observe func(workspace.Runtime) error) (workspace.Runtime, error) {
	value := in.Workspace.Runtime
	ready, cancel := context.WithTimeout(ctx, k.timeout())
	defer cancel()
	for {
		if _, err := k.ensurePolicy(ready, client, in); err != nil {
			return value, err
		}
		volume, err := k.Storage.EnsureVolume(ready, k.Token, in.Workspace)
		if err != nil {
			return value, err
		}
		value.VolumeReady = volume.Bound
		pod, status, err := k.podRequest(ready, client, http.MethodGet, desired.Metadata.Name, nil)
		if err != nil {
			return value, err
		}
		if status == http.StatusNotFound {
			return value, Fail("WORKSPACE_INSTANCE_MISSING")
		}
		if status != http.StatusOK || !k.ownsPod(pod, in.Workspace) || !matchesPodSpec(pod, desired) || pod.Metadata.DeletionTimestamp != nil {
			return value, Fail("WORKSPACE_RESOURCE_CONFLICT")
		}
		if pod.Status.Phase == "Failed" || pod.Status.Phase == "Succeeded" {
			return value, Fail("WORKSPACE_POD_TERMINATED")
		}
		initialized := podCondition(pod, "Initialized")
		value.CodeReady = value.CodeReady || initialized
		value.Phase = "preparing_code"
		if value.VolumeReady && initialized && pod.Status.Phase == "Running" && podCondition(pod, "Ready") {
			if in.Configuration.SSHUser != "" {
				if err := k.checkSSHConfig(ready, client, in.Workspace, pod, in.Configuration); err != nil {
					return value, err
				}
			}
			value.Phase = "checking_services"
			value.IDEReady, value.SSHReady = k.probePod(ready, pod, in)
			if value.IDEReady && value.SSHReady {
				value.Phase = "ready"
				value.GatewayNamespace = k.Storage.Config.Namespace
				return value, observe(value)
			}
		} else {
			value.IDEReady, value.SSHReady = false, false
		}
		if err := observe(value); err != nil {
			return value, err
		}
		if err := delay(ready, k.interval()); err != nil {
			if ctx.Err() == nil {
				return value, Fail("WORKSPACE_READINESS_TIMEOUT")
			}
			return value, err
		}
	}
}

func (k *Kubernetes) ChangeLifecycle(ctx context.Context, in Input, action workspace.Action, observe func(workspace.Runtime) error) (workspace.Runtime, error) {
	switch action {
	case workspace.ActionResume:
		return k.start(ctx, in, true, observe)
	case workspace.ActionPause, workspace.ActionRecycle:
		return k.stop(ctx, in, action, observe)
	default:
		return in.Workspace.Runtime, Fail("WORKSPACE_LIFECYCLE_UNSUPPORTED")
	}
}

func (k *Kubernetes) stop(ctx context.Context, in Input, action workspace.Action, observe func(workspace.Runtime) error) (workspace.Runtime, error) {
	value := in.Workspace.Runtime
	claim, err := k.Storage.desiredClaim(in.Workspace)
	if err != nil {
		return value, err
	}
	client, err := k.client()
	if err != nil {
		return value, err
	}
	defer client.CloseIdleConnections()
	name := claim.Metadata.Name
	value.Phase = string(action) + "_running"
	value.IDEReady, value.SSHReady, value.ModelReady = false, false, false
	value.Health = nil
	pod, status, err := k.podRequest(ctx, client, http.MethodGet, name, nil)
	if err != nil {
		return value, err
	}
	if status != http.StatusNotFound {
		if status != http.StatusOK || !k.ownsPod(pod, in.Workspace) {
			return value, Fail("WORKSPACE_RESOURCE_CONFLICT")
		}
		value.InstanceID = pod.Metadata.UID
		if err := observe(value); err != nil {
			return value, err
		}
		in.Workspace.Runtime = value
		if pod.Metadata.DeletionTimestamp == nil {
			options := map[string]any{"apiVersion": "v1", "kind": "DeleteOptions", "preconditions": map[string]string{"uid": value.InstanceID}}
			_, status, err = k.podRequest(ctx, client, http.MethodDelete, name, options)
			if err != nil {
				return value, err
			}
			if status == http.StatusConflict {
				return value, Fail("WORKSPACE_RESOURCE_CONFLICT")
			}
		}
		wait, cancel := context.WithTimeout(ctx, k.timeout())
		defer cancel()
		for {
			pod, status, err = k.podRequest(wait, client, http.MethodGet, name, nil)
			if err != nil {
				return value, err
			}
			if status == http.StatusNotFound {
				break
			}
			if status != http.StatusOK || !k.ownsPod(pod, in.Workspace) {
				return value, Fail("WORKSPACE_RESOURCE_CONFLICT")
			}
			if err := delay(wait, k.interval()); err != nil {
				return value, err
			}
		}
	}
	if value.VolumeUID != "" && (in.Workspace.RepositoryCredentialID != nil || value.GitPreparationUID != "" || value.GitSecretUID != "") {
		in.Workspace.Runtime = value
		value, err = k.removeGitPreparation(ctx, client, in.Workspace, observe)
		if err != nil {
			return value, err
		}
	}
	if value.VolumeUID != "" && (value.RegistrySecretUID != "" || in.Workspace.EnvironmentVersionID != nil) {
		in.Workspace.Runtime = value
		value, err = k.removeSecret(ctx, client, in.Workspace, registrySecretRole, observe)
		if err != nil {
			return value, err
		}
	}
	if value.VolumeUID != "" && (value.SSHConfigUID != "" || in.Workspace.EnvironmentVersionID != nil) {
		in.Workspace.Runtime = value
		value, err = k.removeSSHConfig(ctx, client, in.Workspace, observe)
		if err != nil {
			return value, err
		}
	}
	if action == workspace.ActionRecycle {
		in.Workspace.Runtime = value
		value, err = k.recyclePolicy(ctx, client, in, observe)
		if err != nil {
			return value, err
		}
	}
	value.InstanceID, value.GatewayNamespace = "", ""
	value.Phase = string(action.CompletedStatus())
	return value, observe(value)
}
