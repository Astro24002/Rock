package workspaceruntime

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"strings"

	"rock/internal/controlplane/workspace"
)

const (
	gitPreparationRole       = "git-prepare"
	gitSecretAnnotation      = "rock.dev/git-secret-uid"
	registrySecretAnnotation = "rock.dev/registry-secret-uid"
)

// The helper is the only container that mounts the Git credential. A checkout
// is published to the persistent data directory by rename on the same volume.
const kubePrivateGitPreparation = `
git_safe() { git -c safe.directory="$PWD" -c core.hooksPath=/dev/null -c init.templateDir= -c protocol.allow=never -c protocol.https.allow=always -c http.followRedirects=false -c http.sslVerify=true -c credential.helper= -c fetch.recurseSubmodules=false "$@"; }
if [ -e /workspace/data ] || [ -L /workspace/data ]; then
  test -d /workspace/data && test ! -L /workspace/data
  cd /workspace/data
  export GIT_CONFIG_GLOBAL=/dev/null
  test "$(cat .git/rock-source-commit)" = "$ROCK_SOURCE_COMMIT"
  test "$(git_safe remote get-url origin)" = "$ROCK_REPOSITORY_URL"
  exit 0
fi
rm -rf /workspace/.rock-preparation
mkdir /workspace/.rock-preparation
cd /workspace/.rock-preparation
git_safe init .
git_safe remote add origin "$ROCK_REPOSITORY_URL"
git_safe fetch --no-tags origin "refs/heads/$ROCK_SOURCE_BRANCH"
git_safe cat-file -e "$ROCK_SOURCE_COMMIT^{commit}"
git_safe merge-base --is-ancestor "$ROCK_SOURCE_COMMIT" FETCH_HEAD
export GIT_CONFIG_GLOBAL=/dev/null
git_safe checkout -b "$ROCK_WORK_BRANCH" "$ROCK_SOURCE_COMMIT"
printf '%s' "$ROCK_SOURCE_COMMIT" > .git/rock-source-commit
cd /workspace
test ! -e data && test ! -L data
mv .rock-preparation data
`

func gitPreparationName(w workspace.Workspace) string {
	return "rock-ws-" + w.ID.String() + "-prepare"
}

func gitConfigForRepository(repo string, auth GitCredential) ([]byte, error) {
	if auth.Username == "" || len(auth.Secret) == 0 || strings.ContainsAny(auth.Username, ":\r\n\x00") {
		return nil, Fail("WORKSPACE_GIT_CREDENTIAL_UNAVAILABLE")
	}
	raw := append(append([]byte(auth.Username), ':'), auth.Secret...)
	defer clear(raw)
	header := base64.StdEncoding.EncodeToString(raw)
	escaped := strings.ReplaceAll(strings.ReplaceAll(repo, `\`, `\\`), `"`, `\"`)
	return []byte("[http \"" + escaped + "\"]\n\textraHeader = Authorization: Basic " + header + "\n"), nil
}

func (k *Kubernetes) desiredGitPreparation(in Input) (kubePod, error) {
	var empty kubePod
	if in.Workspace.RepositoryCredentialID == nil || in.Workspace.Runtime.GitSecretUID == "" {
		return empty, Fail("WORKSPACE_CREDENTIAL_RESOURCE_MISSING")
	}
	// The preparation image is platform-owned; the user's image and registry
	// credentials must not participate in this Pod.
	base := in
	base.Configuration.RegistryCredentialID = nil
	base.Configuration.SSHUser = ""
	pod, err := k.desiredPod(base, true)
	if err != nil {
		return empty, err
	}
	pod.Metadata.Name = gitPreparationName(in.Workspace)
	pod.Metadata.Labels[resourceRoleLabel] = gitPreparationRole
	pod.Metadata.Annotations[credentialAnnotation] = in.Workspace.RepositoryCredentialID.String()
	pod.Metadata.Annotations[gitSecretAnnotation] = in.Workspace.Runtime.GitSecretUID
	pod.Spec.RestartPolicy = "Never"
	deadline := int64(300)
	pod.Spec.ActiveDeadlineSeconds = &deadline
	pod.Spec.Volumes = append(pod.Spec.Volumes,
		map[string]any{"name": "git-credential", "secret": map[string]any{"secretName": kubeSecretName(in.Workspace, gitSecretRole), "defaultMode": 0440}},
		map[string]any{"name": "temporary", "emptyDir": map[string]any{}},
	)
	helper := pod.Spec.InitContainers[0]
	helper.Args = []string{kubePrivateGitPreparation}
	helper.SecurityContext["readOnlyRootFilesystem"] = true
	helper.Env = []map[string]any{
		{"name": "GIT_CONFIG_NOSYSTEM", "value": "1"}, {"name": "GIT_CONFIG_GLOBAL", "value": "/run/rock-git/config"},
		{"name": "GIT_TERMINAL_PROMPT", "value": "0"}, {"name": "HOME", "value": "/tmp"},
		{"name": "ROCK_REPOSITORY_URL", "value": in.RepositoryURL}, {"name": "ROCK_SOURCE_BRANCH", "value": in.Workspace.SourceBranch},
		{"name": "ROCK_SOURCE_COMMIT", "value": in.Workspace.SourceCommit}, {"name": "ROCK_WORK_BRANCH", "value": in.Workspace.WorkBranch},
	}
	helper.VolumeMounts = []map[string]any{
		{"name": "workspace", "mountPath": "/workspace"},
		{"name": "git-credential", "mountPath": "/run/rock-git", "readOnly": true},
		{"name": "temporary", "mountPath": "/tmp"},
	}
	pod.Spec.InitContainers, pod.Spec.Containers = nil, []kubeContainer{helper}
	return pod, nil
}

func (k *Kubernetes) ownsGitPreparation(pod kubePod, w workspace.Workspace) bool {
	claim, err := k.Storage.desiredClaim(w)
	if err != nil || w.RepositoryCredentialID == nil || w.Runtime.VolumeUID == "" ||
		pod.APIVersion != "v1" || pod.Kind != "Pod" || pod.Metadata.Name != gitPreparationName(w) || pod.Metadata.Namespace != claim.Metadata.Namespace ||
		pod.Metadata.UID == "" || len(pod.Metadata.OwnerReferences) != 0 || pod.Metadata.Labels[resourceRoleLabel] != gitPreparationRole ||
		pod.Metadata.Annotations[claimAnnotation] != w.Runtime.VolumeUID || pod.Metadata.Annotations[credentialAnnotation] != w.RepositoryCredentialID.String() ||
		(w.Runtime.GitPreparationUID != "" && w.Runtime.GitPreparationUID != pod.Metadata.UID) ||
		(w.Runtime.GitSecretUID != "" && w.Runtime.GitSecretUID != pod.Metadata.Annotations[gitSecretAnnotation]) ||
		len(pod.Spec.Containers) != 1 || pod.Spec.Containers[0].Name != "prepare" {
		return false
	}
	for key, value := range claim.Metadata.Labels {
		if pod.Metadata.Labels[key] != value {
			return false
		}
	}
	return true
}

func (k *Kubernetes) removeGitPreparation(ctx context.Context, client *http.Client, w workspace.Workspace, observe func(workspace.Runtime) error) (workspace.Runtime, error) {
	value := w.Runtime
	name := gitPreparationName(w)
	pod, status, err := k.podRequest(ctx, client, http.MethodGet, name, nil)
	if err != nil {
		return value, err
	}
	if status != http.StatusNotFound {
		if status != http.StatusOK || !k.ownsGitPreparation(pod, w) {
			return value, Fail("WORKSPACE_RESOURCE_CONFLICT")
		}
		value.GitPreparationUID = pod.Metadata.UID
		if err := observe(value); err != nil {
			return value, err
		}
		w.Runtime = value
		if pod.Metadata.DeletionTimestamp == nil {
			options := map[string]any{"apiVersion": "v1", "kind": "DeleteOptions", "preconditions": map[string]string{"uid": pod.Metadata.UID}}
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
			if status != http.StatusOK || !k.ownsGitPreparation(pod, w) {
				return value, Fail("WORKSPACE_RESOURCE_CONFLICT")
			}
			if err := delay(wait, k.interval()); err != nil {
				return value, err
			}
		}
	}
	value.GitPreparationUID = ""
	if err := observe(value); err != nil {
		return value, err
	}
	w.Runtime = value
	return k.removeSecret(ctx, client, w, gitSecretRole, observe)
}

func (k *Kubernetes) preparePrivateRepository(ctx context.Context, client *http.Client, in Input, observe func(workspace.Runtime) error) (value workspace.Runtime, err error) {
	value = in.Workspace.Runtime
	if in.Workspace.RepositoryCredentialID == nil || k.GitCredentials == nil {
		return value, Fail("WORKSPACE_GIT_HELPER_UNAVAILABLE")
	}
	if !credentialLease(in) {
		return value, ErrLeaseLost
	}
	// Remove preparation left by an interrupted attempt before obtaining fresh
	// authorization. No user Pod is running while this function is called.
	value, err = k.removeGitPreparation(ctx, client, in.Workspace, observe)
	if err != nil {
		return
	}
	in.Workspace.Runtime = value
	auth, err := k.GitCredentials.Load(ctx, in.Claim)
	if err != nil {
		return value, err
	}
	defer clear(auth.Secret)
	if value.CodeReady {
		return value, nil
	}
	config, err := gitConfigForRepository(in.RepositoryURL, auth)
	if err != nil {
		return value, err
	}
	defer clear(config)
	desired, err := k.desiredSecret(in.Workspace, gitSecretRole, *in.Workspace.RepositoryCredentialID, "Opaque", map[string][]byte{"config": config})
	if err != nil {
		return value, err
	}
	uid, err := k.ensureSecret(ctx, client, in.Workspace, gitSecretRole, desired)
	if err != nil {
		return value, err
	}
	value.GitSecretUID, value.Phase = uid, "preparing_code"
	if err = observe(value); err != nil {
		return value, err
	}
	in.Workspace.Runtime = value
	defer func() {
		if ctx.Err() != nil || errors.Is(err, ErrLeaseLost) {
			return
		}
		in.Workspace.Runtime = value
		var cleanupErr error
		value, cleanupErr = k.removeGitPreparation(ctx, client, in.Workspace, observe)
		if cleanupErr != nil {
			err = cleanupErr
		}
	}()
	prep, err := k.desiredGitPreparation(in)
	if err != nil {
		return value, err
	}
	pod, status, err := k.podRequest(ctx, client, http.MethodPost, "", prep)
	if err != nil {
		return value, err
	}
	if status == http.StatusConflict {
		return value, Fail("WORKSPACE_RESOURCE_CONFLICT")
	}
	if status != http.StatusCreated || !k.ownsGitPreparation(pod, in.Workspace) || !matchesPodSpec(pod, prep) {
		return value, Fail("WORKSPACE_RESOURCE_CONFLICT")
	}
	value.GitPreparationUID = pod.Metadata.UID
	if err = observe(value); err != nil {
		return value, err
	}
	in.Workspace.Runtime = value
	wait, cancel := context.WithTimeout(ctx, k.timeout())
	defer cancel()
	for {
		pod, status, err = k.podRequest(wait, client, http.MethodGet, prep.Metadata.Name, nil)
		if err != nil {
			return value, err
		}
		if status != http.StatusOK || !k.ownsGitPreparation(pod, in.Workspace) || !matchesPodSpec(pod, prep) || pod.Metadata.DeletionTimestamp != nil {
			return value, Fail("WORKSPACE_RESOURCE_CONFLICT")
		}
		switch pod.Status.Phase {
		case "Succeeded":
			volume, err := k.Storage.EnsureVolume(wait, k.Token, in.Workspace)
			if err != nil {
				return value, err
			}
			if !volume.Bound {
				return value, Fail("WORKSPACE_VOLUME_NOT_BOUND")
			}
			value.CodeReady, value.VolumeReady = true, true
			return value, nil
		case "Failed":
			return value, Fail("WORKSPACE_CODE_PREPARATION_FAILED")
		}
		if err := delay(wait, k.interval()); err != nil {
			return value, err
		}
	}
}
