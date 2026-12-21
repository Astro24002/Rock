package workspaceruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"

	"rock/internal/controlplane/devenvironment"
	"rock/internal/controlplane/workspace"
)

// Explicit volume and container fields allow comparison with the Pod returned
// by the API, independent of scheduler-assigned fields and harmless defaults.
type kubeContainer struct {
	Name            string           `json:"name"`
	Image           string           `json:"image"`
	ImagePullPolicy string           `json:"imagePullPolicy"`
	Command         []string         `json:"command,omitempty"`
	Args            []string         `json:"args,omitempty"`
	WorkingDir      string           `json:"workingDir,omitempty"`
	Env             []map[string]any `json:"env,omitempty"`
	EnvFrom         []map[string]any `json:"envFrom,omitempty"`
	Ports           []map[string]any `json:"ports,omitempty"`
	VolumeMounts    []map[string]any `json:"volumeMounts"`
	VolumeDevices   []map[string]any `json:"volumeDevices,omitempty"`
	SecurityContext map[string]any   `json:"securityContext"`
	Resources       map[string]any   `json:"resources"`
}

type kubePodCondition struct {
	Type   string `json:"type"`
	Status string `json:"status"`
}

type kubePod struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Metadata   struct {
		Name              string            `json:"name"`
		Namespace         string            `json:"namespace"`
		UID               string            `json:"uid,omitempty"`
		Labels            map[string]string `json:"labels"`
		Annotations       map[string]string `json:"annotations"`
		DeletionTimestamp *string           `json:"deletionTimestamp,omitempty"`
		OwnerReferences   []json.RawMessage `json:"ownerReferences,omitempty"`
	} `json:"metadata"`
	Spec struct {
		AutomountServiceAccountToken *bool            `json:"automountServiceAccountToken"`
		EnableServiceLinks           *bool            `json:"enableServiceLinks"`
		HostNetwork                  bool             `json:"hostNetwork,omitempty"`
		HostPID                      bool             `json:"hostPID,omitempty"`
		HostIPC                      bool             `json:"hostIPC,omitempty"`
		ShareProcessNamespace        bool             `json:"shareProcessNamespace,omitempty"`
		ImagePullSecrets             []map[string]any `json:"imagePullSecrets,omitempty"`
		RestartPolicy                string           `json:"restartPolicy"`
		ActiveDeadlineSeconds        *int64           `json:"activeDeadlineSeconds,omitempty"`
		SecurityContext              map[string]any   `json:"securityContext"`
		Volumes                      []map[string]any `json:"volumes"`
		InitContainers               []kubeContainer  `json:"initContainers"`
		Containers                   []kubeContainer  `json:"containers"`
		EphemeralContainers          []kubeContainer  `json:"ephemeralContainers,omitempty"`
	} `json:"spec"`
	Status struct {
		Phase      string             `json:"phase"`
		PodIP      string             `json:"podIP"`
		Conditions []kubePodCondition `json:"conditions"`
	} `json:"status,omitempty"`
}

const claimAnnotation = "rock.dev/volume-uid"

const kubePrepareRepository = `
mkdir -p /workspace/data
cd /workspace/data
` + prepareRepository

const kubeCheckRepository = `
cd /workspace/data
test -d .git
test "$(cat .git/rock-source-commit)" = "$ROCK_SOURCE_COMMIT"
`

func numericWorkspaceUser(value string) (int64, int64, bool) {
	user, group, ok := strings.Cut(value, ":")
	uid, uerr := strconv.ParseInt(user, 10, 32)
	gid, gerr := strconv.ParseInt(group, 10, 32)
	return uid, gid, ok && uerr == nil && gerr == nil && uid > 0 && gid > 0
}

func (k *Kubernetes) validateStart(in *Input) error {
	w := in.Workspace
	if w.Validate() != nil || in.Configuration.Normalize() != nil || in.Configuration.ImageReference != w.ImageReference ||
		!devenvironment.ValidImageReference(k.PreparationImage) {
		return Fail("WORKSPACE_IMAGE_CONFIGURATION_INVALID")
	}
	if _, _, ok := numericWorkspaceUser(in.Configuration.RunUser); !ok {
		return Fail("WORKSPACE_KUBERNETES_USER_INVALID")
	}
	if w.ModelBindingID != nil {
		return Fail("WORKSPACE_KUBERNETES_CREDENTIALS_UNSUPPORTED")
	}
	repo, err := url.Parse(in.RepositoryURL)
	if err != nil || repo.Scheme != "https" || repo.Hostname() == "" || repo.User != nil || repo.RawQuery != "" || repo.Fragment != "" || repo.ForceQuery {
		return Fail("WORKSPACE_REPOSITORY_URL_INVALID")
	}
	return nil
}

func (k *Kubernetes) desiredPod(in Input, resume bool) (kubePod, error) {
	var pod kubePod
	claim, err := k.Storage.desiredClaim(in.Workspace)
	if err != nil {
		return pod, err
	}
	if in.Workspace.Runtime.VolumeUID == "" {
		return pod, Fail("WORKSPACE_VOLUME_MISSING")
	}
	uid, gid, ok := numericWorkspaceUser(in.Configuration.RunUser)
	if !ok {
		return pod, Fail("WORKSPACE_KUBERNETES_USER_INVALID")
	}
	pod.APIVersion, pod.Kind = "v1", "Pod"
	pod.Metadata.Name = claim.Metadata.Name
	pod.Metadata.Namespace = claim.Metadata.Namespace
	pod.Metadata.Labels = claim.Metadata.Labels
	pod.Metadata.Annotations = map[string]string{claimAnnotation: in.Workspace.Runtime.VolumeUID}
	off := false
	pod.Spec.AutomountServiceAccountToken = &off
	pod.Spec.EnableServiceLinks = &off
	pod.Spec.RestartPolicy = "OnFailure"
	pod.Spec.SecurityContext = map[string]any{
		"runAsUser": uid, "runAsGroup": gid, "runAsNonRoot": true, "fsGroup": gid,
		"fsGroupChangePolicy": "OnRootMismatch",
		"seccompProfile":      map[string]any{"type": "RuntimeDefault"},
	}
	pod.Spec.Volumes = []map[string]any{{"name": "workspace", "persistentVolumeClaim": map[string]any{"claimName": claim.Metadata.Name}}}
	container := func(name, image string) kubeContainer {
		return kubeContainer{
			Name: name, Image: image, ImagePullPolicy: "Always",
			SecurityContext: map[string]any{"allowPrivilegeEscalation": false, "privileged": false, "capabilities": map[string]any{"drop": []string{"ALL"}}},
			Resources: map[string]any{
				"requests": map[string]string{"cpu": "100m", "memory": "128Mi"},
				"limits":   map[string]string{"cpu": "1", "memory": "2Gi"},
			},
		}
	}
	init := container("prepare", k.PreparationImage)
	init.Command = []string{"/bin/sh", "-eu", "-c"}
	init.Args = []string{kubePrepareRepository}
	init.Env = []map[string]any{
		{"name": "ROCK_SOURCE_COMMIT", "value": in.Workspace.SourceCommit},
	}
	init.VolumeMounts = []map[string]any{{"name": "workspace", "mountPath": "/workspace"}}
	if resume || in.Workspace.RepositoryCredentialID != nil {
		init.Args = []string{kubeCheckRepository}
		init.VolumeMounts[0]["readOnly"] = true
	} else {
		init.Env = append(init.Env,
			map[string]any{"name": "GIT_TERMINAL_PROMPT", "value": "0"},
			map[string]any{"name": "GIT_CONFIG_NOSYSTEM", "value": "1"},
			map[string]any{"name": "GIT_CONFIG_GLOBAL", "value": "/dev/null"},
			map[string]any{"name": "HOME", "value": "/tmp"},
			map[string]any{"name": "ROCK_REPOSITORY_URL", "value": in.RepositoryURL},
			map[string]any{"name": "ROCK_SOURCE_BRANCH", "value": in.Workspace.SourceBranch},
			map[string]any{"name": "ROCK_WORK_BRANCH", "value": in.Workspace.WorkBranch},
		)
	}
	main := container("environment", in.Workspace.ImageReference)
	main.WorkingDir = "/workspace"
	main.Command = in.Configuration.StartupCommand
	main.VolumeMounts = []map[string]any{{"name": "workspace", "mountPath": "/workspace", "subPath": "data"}}
	if in.Configuration.SSHUser != "" {
		if in.Workspace.Runtime.SSHConfigUID == "" {
			return pod, Fail("WORKSPACE_SSH_CONFIG_MISSING")
		}
		pod.Metadata.Annotations[sshConfigAnnotation] = in.Workspace.Runtime.SSHConfigUID
		pod.Spec.Volumes = append(pod.Spec.Volumes, map[string]any{"name": sshConfigRole, "configMap": map[string]any{"name": kubeSSHConfigName(in.Workspace), "defaultMode": 0444}})
		main.VolumeMounts = append(main.VolumeMounts, map[string]any{"name": sshConfigRole, "mountPath": "/run/rock-ssh", "readOnly": true})
		main.Env = append(main.Env, map[string]any{"name": "ROCK_SSH_AUTHORIZED_KEYS_FILE", "value": sshKeysPath})
	}
	if in.Configuration.RegistryCredentialID != nil {
		if in.Workspace.Runtime.RegistrySecretUID == "" {
			return pod, Fail("WORKSPACE_CREDENTIAL_RESOURCE_MISSING")
		}
		pod.Spec.ImagePullSecrets = []map[string]any{{"name": kubeSecretName(in.Workspace, registrySecretRole)}}
		pod.Metadata.Annotations[registrySecretAnnotation] = in.Workspace.Runtime.RegistrySecretUID
	}
	pod.Spec.InitContainers, pod.Spec.Containers = []kubeContainer{init}, []kubeContainer{main}
	return pod, nil
}

func (k *Kubernetes) ownsPod(pod kubePod, w workspace.Workspace) bool {
	claim, err := k.Storage.desiredClaim(w)
	if err != nil || pod.APIVersion != "v1" || pod.Kind != "Pod" || pod.Metadata.Name != claim.Metadata.Name ||
		pod.Metadata.Namespace != claim.Metadata.Namespace || pod.Metadata.UID == "" || len(pod.Metadata.OwnerReferences) != 0 ||
		w.Runtime.VolumeUID == "" || pod.Metadata.Annotations[claimAnnotation] != w.Runtime.VolumeUID ||
		(w.Runtime.InstanceID != "" && pod.Metadata.UID != w.Runtime.InstanceID) ||
		(w.Runtime.RegistrySecretUID != "" && pod.Metadata.Annotations[registrySecretAnnotation] != w.Runtime.RegistrySecretUID) ||
		(w.Runtime.SSHConfigUID != "" && pod.Metadata.Annotations[sshConfigAnnotation] != w.Runtime.SSHConfigUID) ||
		len(pod.Spec.Containers) != 1 || pod.Spec.Containers[0].Image != w.ImageReference {
		return false
	}
	for key, value := range claim.Metadata.Labels {
		if pod.Metadata.Labels[key] != value {
			return false
		}
	}
	return true
}

func matchesPodSpec(actual, desired kubePod) bool {
	// Normalize numeric values and string slices to the API's JSON representation.
	data, err := json.Marshal(desired.Spec)
	if err != nil {
		return false
	}
	var normalized kubePod
	if json.Unmarshal(data, &normalized.Spec) != nil {
		return false
	}
	return reflect.DeepEqual(actual.Spec, normalized.Spec)
}

func (k *Kubernetes) podRequest(ctx context.Context, client *http.Client, method, name string, body any) (kubePod, int, error) {
	var pod kubePod
	path := "/api/v1/namespaces/" + k.Storage.Config.Namespace + "/pods"
	if name != "" {
		path += "/" + name
	}
	status, err := k.resourceRequest(ctx, client, method, path, body, &pod, "WORKSPACE_POD_REQUEST_FAILED", "WORKSPACE_POD_RESPONSE_INVALID")
	return pod, status, err
}

func (k *Kubernetes) resourceRequest(ctx context.Context, client *http.Client, method, path string, body, output any, requestFailure, responseFailure string) (int, error) {
	var payload []byte
	var err error
	if body != nil {
		payload, err = json.Marshal(body)
		if err != nil {
			return 0, err
		}
	}
	request, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(k.Storage.Config.Endpoint, "/")+path, bytes.NewReader(payload))
	if err != nil {
		return 0, Fail("WORKSPACE_KUBERNETES_UNAVAILABLE")
	}
	request.Header.Set("Authorization", "Bearer "+string(bytes.TrimSpace(k.Token)))
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return 0, Fail("WORKSPACE_KUBERNETES_UNAVAILABLE")
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusOK, http.StatusCreated, http.StatusAccepted:
		if method != http.MethodDelete && output != nil && json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(output) != nil {
			return response.StatusCode, Fail(responseFailure)
		}
	case http.StatusNotFound, http.StatusConflict:
	case http.StatusUnauthorized, http.StatusForbidden:
		return response.StatusCode, Fail("WORKSPACE_KUBERNETES_ACCESS_DENIED")
	default:
		return response.StatusCode, Fail(requestFailure)
	}
	return response.StatusCode, nil
}
