package workspaceruntime

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/google/uuid"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/workspace"
)

const (
	gitSecretRole        = "git"
	registrySecretRole   = "pull"
	credentialAnnotation = "rock.dev/credential-id"
	resourceRoleLabel    = "rock.dev/workspace-role"
)

type kubeSecret struct {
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
	Type      string            `json:"type"`
	Immutable *bool             `json:"immutable"`
	Data      map[string][]byte `json:"data"`
}

func (s kubeSecret) clearData() {
	for _, value := range s.Data {
		clear(value)
	}
}

func kubeSecretName(w workspace.Workspace, role string) string {
	return "rock-ws-" + w.ID.String() + "-" + role
}

func secretUID(value *workspace.Runtime, role string) *string {
	if role == gitSecretRole {
		return &value.GitSecretUID
	}
	return &value.RegistrySecretUID
}

func credentialLease(in Input) bool {
	return in.Claim.WorkspaceID == in.Workspace.ID && in.Claim.Token != uuid.Nil && in.Claim.Token == in.AttemptID && in.Claim.MessageID != uuid.Nil
}

func (k *Kubernetes) desiredSecret(w workspace.Workspace, role string, id uuid.UUID, kind string, data map[string][]byte) (kubeSecret, error) {
	var secret kubeSecret
	claim, err := k.Storage.desiredClaim(w)
	if err != nil {
		return secret, err
	}
	if w.Runtime.VolumeUID == "" || id == uuid.Nil {
		return secret, Fail("WORKSPACE_RESOURCE_CONFLICT")
	}
	secret.APIVersion, secret.Kind = "v1", "Secret"
	secret.Metadata.Name, secret.Metadata.Namespace = kubeSecretName(w, role), claim.Metadata.Namespace
	secret.Metadata.Labels = claim.Metadata.Labels
	secret.Metadata.Labels[resourceRoleLabel] = role
	secret.Metadata.Annotations = map[string]string{claimAnnotation: w.Runtime.VolumeUID, credentialAnnotation: id.String()}
	immutable := true
	secret.Type, secret.Immutable, secret.Data = kind, &immutable, data
	return secret, nil
}

func (k *Kubernetes) ownsSecret(secret kubeSecret, w workspace.Workspace, role string, binding string) bool {
	claim, err := k.Storage.desiredClaim(w)
	if err != nil || secret.APIVersion != "v1" || secret.Kind != "Secret" || secret.Metadata.Name != kubeSecretName(w, role) ||
		secret.Metadata.Namespace != claim.Metadata.Namespace || secret.Metadata.UID == "" || len(secret.Metadata.OwnerReferences) != 0 ||
		secret.Metadata.Labels[resourceRoleLabel] != role || w.Runtime.VolumeUID == "" || secret.Metadata.Annotations[claimAnnotation] != w.Runtime.VolumeUID {
		return false
	}
	if expected := *secretUID(&w.Runtime, role); expected != "" && expected != secret.Metadata.UID {
		return false
	}
	credentialID, err := uuid.Parse(secret.Metadata.Annotations[credentialAnnotation])
	if err != nil || credentialID == uuid.Nil || (binding != "" && credentialID.String() != binding) {
		return false
	}
	for key, value := range claim.Metadata.Labels {
		if secret.Metadata.Labels[key] != value {
			return false
		}
	}
	return true
}

func (k *Kubernetes) secretRequest(ctx context.Context, client *http.Client, method, name string, body any) (kubeSecret, int, error) {
	var secret kubeSecret
	path := "/api/v1/namespaces/" + k.Storage.Config.Namespace + "/secrets"
	if name != "" {
		path += "/" + name
	}
	status, err := k.resourceRequest(ctx, client, method, path, body, &secret, "WORKSPACE_CREDENTIAL_REQUEST_FAILED", "WORKSPACE_CREDENTIAL_RESPONSE_INVALID")
	if err != nil {
		secret.clearData()
	}
	return secret, status, err
}

func (k *Kubernetes) ensureSecret(ctx context.Context, client *http.Client, w workspace.Workspace, role string, desired kubeSecret) (string, error) {
	name := desired.Metadata.Name
	current, status, err := k.secretRequest(ctx, client, http.MethodGet, name, nil)
	if err != nil {
		return "", err
	}
	if status == http.StatusNotFound {
		if *secretUID(&w.Runtime, role) != "" {
			return "", Fail("WORKSPACE_CREDENTIAL_RESOURCE_MISSING")
		}
		current, status, err = k.secretRequest(ctx, client, http.MethodPost, "", desired)
		if err != nil {
			return "", err
		}
		if status == http.StatusConflict {
			current.clearData()
			current, status, err = k.secretRequest(ctx, client, http.MethodGet, name, nil)
			if err != nil {
				return "", err
			}
		}
	}
	defer current.clearData()
	if (status != http.StatusOK && status != http.StatusCreated) || !k.ownsSecret(current, w, role, desired.Metadata.Annotations[credentialAnnotation]) ||
		current.Metadata.DeletionTimestamp != nil || current.Type != desired.Type || current.Immutable == nil || !*current.Immutable {
		return "", Fail("WORKSPACE_RESOURCE_CONFLICT")
	}
	if len(current.Data) != len(desired.Data) {
		return "", Fail("WORKSPACE_CREDENTIAL_CHANGED")
	}
	for key, value := range desired.Data {
		if !bytes.Equal(current.Data[key], value) {
			return "", Fail("WORKSPACE_CREDENTIAL_CHANGED")
		}
	}
	return current.Metadata.UID, nil
}

func (k *Kubernetes) removeSecret(ctx context.Context, client *http.Client, w workspace.Workspace, role string, observe func(workspace.Runtime) error) (workspace.Runtime, error) {
	value := w.Runtime
	name := kubeSecretName(w, role)
	binding := ""
	if role == gitSecretRole && w.RepositoryCredentialID != nil {
		binding = w.RepositoryCredentialID.String()
	}
	current, status, err := k.secretRequest(ctx, client, http.MethodGet, name, nil)
	current.clearData()
	if err != nil {
		return value, err
	}
	if status != http.StatusNotFound {
		if status != http.StatusOK || !k.ownsSecret(current, w, role, binding) {
			return value, Fail("WORKSPACE_RESOURCE_CONFLICT")
		}
		*secretUID(&value, role) = current.Metadata.UID
		if err := observe(value); err != nil {
			return value, err
		}
		w.Runtime = value
		if current.Metadata.DeletionTimestamp == nil {
			options := map[string]any{"apiVersion": "v1", "kind": "DeleteOptions", "preconditions": map[string]string{"uid": current.Metadata.UID}}
			_, status, err = k.secretRequest(ctx, client, http.MethodDelete, name, options)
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
			current, status, err = k.secretRequest(wait, client, http.MethodGet, name, nil)
			current.clearData()
			if err != nil {
				return value, err
			}
			if status == http.StatusNotFound {
				break
			}
			if status != http.StatusOK || !k.ownsSecret(current, w, role, binding) {
				return value, Fail("WORKSPACE_RESOURCE_CONFLICT")
			}
			if err := delay(wait, k.interval()); err != nil {
				return value, err
			}
		}
	}
	*secretUID(&value, role) = ""
	return value, observe(value)
}

func dockerConfigJSON(auth RegistryCredential, image string) ([]byte, error) {
	if auth.Username == "" || len(auth.Secret) == 0 || !credential.MatchesRegistryImage(credential.Metadata{Kind: credential.Registry, Status: "active", Endpoint: auth.Endpoint}, image) {
		return nil, Fail("REGISTRY_CREDENTIAL_UNAVAILABLE")
	}
	origin, err := credential.RegistryOrigin(image)
	if err != nil {
		return nil, Fail("REGISTRY_CREDENTIAL_UNAVAILABLE")
	}
	server := strings.TrimPrefix(origin, "https://")
	if server == "docker.io" {
		server = "https://index.docker.io/v1/"
	}
	raw := append(append([]byte(auth.Username), ':'), auth.Secret...)
	defer clear(raw)
	return json.Marshal(map[string]any{"auths": map[string]any{server: map[string]string{"auth": base64.StdEncoding.EncodeToString(raw)}}})
}

func (k *Kubernetes) ensureRegistryCredential(ctx context.Context, client *http.Client, in Input, observe func(workspace.Runtime) error) (workspace.Runtime, error) {
	value := in.Workspace.Runtime
	if in.Configuration.RegistryCredentialID == nil || k.RegistryCredentials == nil {
		return value, Fail("REGISTRY_CREDENTIAL_UNAVAILABLE")
	}
	if !credentialLease(in) {
		return value, ErrLeaseLost
	}
	auth, err := k.RegistryCredentials.LoadWorkspace(ctx, in.Claim)
	if err != nil {
		return value, err
	}
	defer clear(auth.Secret)
	data, err := dockerConfigJSON(auth, in.Workspace.ImageReference)
	if err != nil {
		return value, err
	}
	defer clear(data)
	desired, err := k.desiredSecret(in.Workspace, registrySecretRole, *in.Configuration.RegistryCredentialID, "kubernetes.io/dockerconfigjson", map[string][]byte{".dockerconfigjson": data})
	if err != nil {
		return value, err
	}
	uid, err := k.ensureSecret(ctx, client, in.Workspace, registrySecretRole, desired)
	if err != nil {
		return value, err
	}
	value.RegistrySecretUID = uid
	return value, observe(value)
}
