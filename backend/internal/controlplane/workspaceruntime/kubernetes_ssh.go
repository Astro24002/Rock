package workspaceruntime

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"rock/internal/controlplane/devenvironment"
	"rock/internal/controlplane/sshkey"
	"rock/internal/controlplane/workspace"
)

const (
	sshConfigRole       = "ssh-keys"
	sshConfigAnnotation = "rock.dev/ssh-config-uid"
	sshKeysPath         = "/run/rock-ssh/authorized_keys"
)

type kubeSSHConfig struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Metadata   struct {
		Name              string            `json:"name"`
		Namespace         string            `json:"namespace"`
		UID               string            `json:"uid,omitempty"`
		ResourceVersion   string            `json:"resourceVersion,omitempty"`
		Labels            map[string]string `json:"labels"`
		Annotations       map[string]string `json:"annotations"`
		DeletionTimestamp *string           `json:"deletionTimestamp,omitempty"`
		OwnerReferences   []json.RawMessage `json:"ownerReferences,omitempty"`
	} `json:"metadata"`
	Data       map[string]string `json:"data"`
	BinaryData map[string][]byte `json:"binaryData,omitempty"`
	Immutable  *bool             `json:"immutable,omitempty"`
}

func kubeSSHConfigName(w workspace.Workspace) string { return kubeSecretName(w, sshConfigRole) }

func (k *Kubernetes) desiredSSHConfig(w workspace.Workspace, keys string) (kubeSSHConfig, error) {
	var config kubeSSHConfig
	claim, err := k.Storage.desiredClaim(w)
	if err != nil || w.Runtime.VolumeUID == "" || len(keys) > 256*1024 {
		return config, Fail("WORKSPACE_SSH_KEY_SYNC_FAILED")
	}
	config.APIVersion, config.Kind = "v1", "ConfigMap"
	config.Metadata.Name, config.Metadata.Namespace = kubeSSHConfigName(w), claim.Metadata.Namespace
	config.Metadata.Labels = claim.Metadata.Labels
	config.Metadata.Labels[resourceRoleLabel] = sshConfigRole
	config.Metadata.Annotations = map[string]string{claimAnnotation: w.Runtime.VolumeUID}
	config.Data = map[string]string{"authorized_keys": keys}
	return config, nil
}

func (k *Kubernetes) ownsSSHConfig(actual kubeSSHConfig, w workspace.Workspace) bool {
	desired, err := k.desiredSSHConfig(w, "")
	if err != nil || actual.APIVersion != "v1" || actual.Kind != "ConfigMap" || actual.Metadata.Name != desired.Metadata.Name ||
		actual.Metadata.Namespace != desired.Metadata.Namespace || actual.Metadata.UID == "" || actual.Metadata.ResourceVersion == "" ||
		actual.Metadata.Annotations[claimAnnotation] != w.Runtime.VolumeUID || len(actual.Metadata.OwnerReferences) != 0 ||
		(w.Runtime.SSHConfigUID != "" && w.Runtime.SSHConfigUID != actual.Metadata.UID) ||
		(actual.Immutable != nil && *actual.Immutable) || len(actual.BinaryData) != 0 {
		return false
	}
	for key, value := range desired.Metadata.Labels {
		if actual.Metadata.Labels[key] != value {
			return false
		}
	}
	return true
}

func (k *Kubernetes) sshConfigRequest(ctx context.Context, client *http.Client, method, name string, body any) (kubeSSHConfig, int, error) {
	var config kubeSSHConfig
	path := "/api/v1/namespaces/" + k.Storage.Config.Namespace + "/configmaps"
	if name != "" {
		path += "/" + name
	}
	status, err := k.resourceRequest(ctx, client, method, path, body, &config, "WORKSPACE_SSH_KEY_SYNC_FAILED", "WORKSPACE_SSH_KEY_SYNC_FAILED")
	return config, status, err
}

func (k *Kubernetes) ensureSSHConfig(ctx context.Context, client *http.Client, w workspace.Workspace, keys string, create bool) (string, error) {
	desired, err := k.desiredSSHConfig(w, keys)
	if err != nil {
		return "", err
	}
	name := desired.Metadata.Name
	current, status, err := k.sshConfigRequest(ctx, client, http.MethodGet, name, nil)
	if err != nil {
		return "", err
	}
	if status == http.StatusNotFound {
		if !create || w.Runtime.SSHConfigUID != "" {
			return "", Fail("WORKSPACE_SSH_CONFIG_MISSING")
		}
		current, status, err = k.sshConfigRequest(ctx, client, http.MethodPost, "", desired)
		if err != nil {
			return "", err
		}
		if status == http.StatusConflict {
			current, status, err = k.sshConfigRequest(ctx, client, http.MethodGet, name, nil)
			if err != nil {
				return "", err
			}
		}
	}
	if (status != http.StatusOK && status != http.StatusCreated) || !k.ownsSSHConfig(current, w) || current.Metadata.DeletionTimestamp != nil {
		return "", Fail("WORKSPACE_RESOURCE_CONFLICT")
	}
	if !reflect.DeepEqual(current.Data, desired.Data) {
		desired.Metadata.UID, desired.Metadata.ResourceVersion = current.Metadata.UID, current.Metadata.ResourceVersion
		current, status, err = k.sshConfigRequest(ctx, client, http.MethodPut, name, desired)
		if err != nil {
			return "", err
		}
		if status != http.StatusOK || !k.ownsSSHConfig(current, w) || current.Metadata.UID != desired.Metadata.UID ||
			current.Metadata.DeletionTimestamp != nil || !reflect.DeepEqual(current.Data, desired.Data) {
			return "", Fail("WORKSPACE_RESOURCE_CONFLICT")
		}
	}
	return current.Metadata.UID, nil
}

func (k *Kubernetes) removeSSHConfig(ctx context.Context, client *http.Client, w workspace.Workspace, observe func(workspace.Runtime) error) (workspace.Runtime, error) {
	value := w.Runtime
	name := kubeSSHConfigName(w)
	current, status, err := k.sshConfigRequest(ctx, client, http.MethodGet, name, nil)
	if err != nil {
		return value, err
	}
	if status != http.StatusNotFound {
		if status != http.StatusOK || !k.ownsSSHConfig(current, w) {
			return value, Fail("WORKSPACE_RESOURCE_CONFLICT")
		}
		value.SSHConfigUID = current.Metadata.UID
		if err := observe(value); err != nil {
			return value, err
		}
		w.Runtime = value
		if current.Metadata.DeletionTimestamp == nil {
			options := map[string]any{"apiVersion": "v1", "kind": "DeleteOptions", "preconditions": map[string]string{"uid": current.Metadata.UID}}
			_, status, err = k.sshConfigRequest(ctx, client, http.MethodDelete, name, options)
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
			current, status, err = k.sshConfigRequest(wait, client, http.MethodGet, name, nil)
			if err != nil {
				return value, err
			}
			if status == http.StatusNotFound {
				break
			}
			if status != http.StatusOK || !k.ownsSSHConfig(current, w) {
				return value, Fail("WORKSPACE_RESOURCE_CONFLICT")
			}
			if err := delay(wait, k.interval()); err != nil {
				return value, err
			}
		}
	}
	value.SSHConfigUID, value.SSHKeyFingerprints = "", nil
	return value, observe(value)
}

func (k *Kubernetes) ReconcileSSH(ctx context.Context, store SSHSyncStore) error {
	return reconcileSSH(ctx, store, func(w workspace.Workspace) bool {
		return w.Runtime.Backend == "kubernetes" && w.Runtime.Namespace == k.Storage.Config.Namespace &&
			w.Runtime.GatewayNamespace == w.Runtime.Namespace && w.Runtime.SSHConfigUID != "" && w.Runtime.SSHReady
	}, k.SyncSSH)
}

func (p PlatformKubernetes) ReconcileSSH(ctx context.Context, store SSHSyncStore) error {
	k, err := p.provider()
	if err != nil {
		return err
	}
	defer clear(k.Token)
	return k.ReconcileSSH(ctx, store)
}

// Capture the host key during SSH key exchange without sending user credentials.
func sandboxHostKey(ctx context.Context, address, user string) (string, error) {
	conn, err := (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, "tcp", address)
	if err != nil {
		return "", Fail("WORKSPACE_SSH_HOST_KEY_INVALID")
	}
	defer conn.Close()
	deadline := time.Now().Add(3 * time.Second)
	if end, ok := ctx.Deadline(); ok && end.Before(deadline) {
		deadline = end
	}
	_ = conn.SetDeadline(deadline)
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	var public string
	stopHandshake := errors.New("host key observed")
	client, _, _, err := ssh.NewClientConn(conn, address, &ssh.ClientConfig{User: user, HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
		public = string(ssh.MarshalAuthorizedKey(key))
		return stopHandshake
	}})
	if client != nil {
		_ = client.Close()
	}
	if !errors.Is(err, stopHandshake) {
		return "", Fail("WORKSPACE_SSH_HOST_KEY_INVALID")
	}
	normalized, _, err := sshkey.Normalize(public)
	if err != nil {
		return "", Fail("WORKSPACE_SSH_HOST_KEY_INVALID")
	}
	return normalized, nil
}

func (k *Kubernetes) SyncSSH(ctx context.Context, in Input, keys []sshkey.Key) (workspace.Runtime, error) {
	w, value := in.Workspace, in.Workspace.Runtime
	if in.Configuration.Normalize() != nil {
		return value, Fail("WORKSPACE_IMAGE_CONFIGURATION_INVALID")
	}
	contents, fingerprints, err := authorizedSSHKeys(keys)
	if err != nil {
		return value, err
	}
	address, err := k.ResolveSSHAddress(ctx, w, in.Configuration)
	if err != nil {
		return value, err
	}
	host, err := sandboxHostKey(ctx, net.JoinHostPort(address, strconv.Itoa(in.Configuration.SSHPort)), in.Configuration.SSHUser)
	if err != nil || (value.SSHHostKey != "" && value.SSHHostKey != host) {
		return value, Fail("WORKSPACE_SSH_HOST_KEY_INVALID")
	}
	client, err := k.client()
	if err != nil {
		return value, err
	}
	defer client.CloseIdleConnections()
	uid, err := k.ensureSSHConfig(ctx, client, w, contents, false)
	if err != nil || uid != value.SSHConfigUID {
		return value, Fail("WORKSPACE_SSH_KEY_SYNC_FAILED")
	}
	current, err := k.ResolveSSHAddress(ctx, w, in.Configuration)
	if err != nil || current != address {
		return value, Fail("WORKSPACE_RESOURCE_CONFLICT")
	}
	value.SSHHostKey, value.SSHKeyFingerprints = host, fingerprints
	return value, nil
}

func (k *Kubernetes) checkSSHConfig(ctx context.Context, client *http.Client, w workspace.Workspace, pod kubePod, cfg devenvironment.Configuration) error {
	if cfg.SSHUser == "" || w.Runtime.SSHConfigUID == "" || len(pod.Spec.Containers) != 1 || pod.Metadata.Annotations[sshConfigAnnotation] != w.Runtime.SSHConfigUID {
		return Fail("WORKSPACE_SSH_CONFIG_MISSING")
	}
	volume, mount, env := false, false, false
	for _, v := range pod.Spec.Volumes {
		if v["name"] == sshConfigRole {
			ref, ok := v["configMap"].(map[string]any)
			volume = ok && ref["name"] == kubeSSHConfigName(w)
		}
	}
	for _, m := range pod.Spec.Containers[0].VolumeMounts {
		if m["name"] == sshConfigRole && m["mountPath"] == "/run/rock-ssh" && m["readOnly"] == true && m["subPath"] == nil && m["subPathExpr"] == nil {
			mount = true
		}
	}
	for _, e := range pod.Spec.Containers[0].Env {
		if e["name"] == "ROCK_SSH_AUTHORIZED_KEYS_FILE" && e["value"] == sshKeysPath {
			env = true
		}
	}
	if !volume || !mount || !env {
		return Fail("WORKSPACE_RESOURCE_CONFLICT")
	}
	config, status, err := k.sshConfigRequest(ctx, client, http.MethodGet, kubeSSHConfigName(w), nil)
	if err != nil || status != http.StatusOK || !k.ownsSSHConfig(config, w) || config.Metadata.DeletionTimestamp != nil {
		return Fail("WORKSPACE_SSH_CONFIG_MISSING")
	}
	if _, ok := config.Data["authorized_keys"]; !ok || len(config.Data) != 1 || strings.ContainsRune(config.Data["authorized_keys"], 0) {
		return Fail("WORKSPACE_RESOURCE_CONFLICT")
	}
	return nil
}
