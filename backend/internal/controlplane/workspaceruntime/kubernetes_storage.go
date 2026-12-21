package workspaceruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/workspace"
)

// KubernetesStorage allocates persistent storage in an operator-provisioned
// development namespace. Its caller must hold the Workspace execution lock.
type KubernetesStorage struct {
	Config       credential.KubeConfig
	StorageClass string
	SizeGi       int
}

type PersistentVolumeClaim struct {
	Name  string
	UID   string
	Bound bool
}

type volumeClaimSpec struct {
	StorageClassName string           `json:"storageClassName"`
	AccessModes      []string         `json:"accessModes"`
	VolumeMode       string           `json:"volumeMode"`
	DataSource       *json.RawMessage `json:"dataSource,omitempty"`
	DataSourceRef    *json.RawMessage `json:"dataSourceRef,omitempty"`
	Selector         *json.RawMessage `json:"selector,omitempty"`
	Resources        struct {
		Requests map[string]string `json:"requests"`
	} `json:"resources"`
}

type volumeClaimObject struct {
	APIVersion string `json:"apiVersion"`
	Kind       string `json:"kind"`
	Metadata   struct {
		Name              string            `json:"name"`
		Namespace         string            `json:"namespace"`
		Labels            map[string]string `json:"labels"`
		UID               string            `json:"uid,omitempty"`
		DeletionTimestamp *string           `json:"deletionTimestamp,omitempty"`
		OwnerReferences   []json.RawMessage `json:"ownerReferences,omitempty"`
	} `json:"metadata"`
	Spec   volumeClaimSpec `json:"spec"`
	Status struct {
		Phase string `json:"phase"`
	} `json:"status,omitempty"`
}

var storageClassSegment = regexp.MustCompile(`^[a-z0-9](?:[-a-z0-9]*[a-z0-9])?$`)

func validStorageClass(name string) bool {
	if name == "" || len(name) > 253 {
		return false
	}
	for _, segment := range strings.Split(name, ".") {
		if len(segment) > 63 || !storageClassSegment.MatchString(segment) {
			return false
		}
	}
	return true
}

func (s KubernetesStorage) desiredClaim(w workspace.Workspace) (volumeClaimObject, error) {
	var obj volumeClaimObject
	if w.ID == uuid.Nil || w.TeamID == uuid.Nil || w.ProjectID == uuid.Nil || w.OwnerUserID == uuid.Nil ||
		!validStorageClass(s.StorageClass) || s.SizeGi <= 0 {
		return obj, Fail("WORKSPACE_STORAGE_CONFIGURATION_INVALID")
	}
	obj.APIVersion, obj.Kind = "v1", "PersistentVolumeClaim"
	obj.Metadata.Name = "rock-ws-" + w.ID.String()
	obj.Metadata.Namespace = s.Config.Namespace
	obj.Metadata.Labels = map[string]string{
		"rock.dev/workspace-id": w.ID.String(),
		"rock.dev/team-id":      w.TeamID.String(),
		"rock.dev/project-id":   w.ProjectID.String(),
		"rock.dev/owner-id":     w.OwnerUserID.String(),
	}
	obj.Spec.StorageClassName = s.StorageClass
	obj.Spec.AccessModes = []string{"ReadWriteOnce"}
	obj.Spec.VolumeMode = "Filesystem"
	obj.Spec.Resources.Requests = map[string]string{"storage": strconv.Itoa(s.SizeGi) + "Gi"}
	owner := w.Runtime.OwnershipNamespace()
	if (w.Runtime.Backend != "" && w.Runtime.Backend != "kubernetes") ||
		(owner != "" && owner != s.Config.Namespace) ||
		(w.Runtime.VolumeName != "" && w.Runtime.VolumeName != obj.Metadata.Name) {
		return obj, Fail("WORKSPACE_RESOURCE_CONFLICT")
	}
	return obj, nil
}

func validateVolumeClaim(current, desired volumeClaimObject, expectedUID string) (PersistentVolumeClaim, error) {
	var result PersistentVolumeClaim
	if current.Kind != desired.Kind || current.APIVersion != desired.APIVersion ||
		current.Metadata.Name != desired.Metadata.Name || current.Metadata.Namespace != desired.Metadata.Namespace ||
		current.Metadata.UID == "" || (expectedUID != "" && current.Metadata.UID != expectedUID) ||
		current.Metadata.DeletionTimestamp != nil || len(current.Metadata.OwnerReferences) != 0 {
		return result, Fail("WORKSPACE_RESOURCE_CONFLICT")
	}
	for key, value := range desired.Metadata.Labels {
		if current.Metadata.Labels[key] != value {
			return result, Fail("WORKSPACE_RESOURCE_CONFLICT")
		}
	}
	if current.Spec.StorageClassName != desired.Spec.StorageClassName ||
		len(current.Spec.AccessModes) != 1 || current.Spec.AccessModes[0] != "ReadWriteOnce" ||
		current.Spec.VolumeMode != "Filesystem" ||
		current.Spec.DataSource != nil || current.Spec.DataSourceRef != nil || current.Spec.Selector != nil ||
		current.Spec.Resources.Requests["storage"] != desired.Spec.Resources.Requests["storage"] {
		return result, Fail("WORKSPACE_STORAGE_CONFIGURATION_CONFLICT")
	}
	switch current.Status.Phase {
	case "", "Pending", "Bound":
		return PersistentVolumeClaim{Name: current.Metadata.Name, UID: current.Metadata.UID, Bound: current.Status.Phase == "Bound"}, nil
	case "Lost":
		return result, Fail("WORKSPACE_VOLUME_LOST")
	default:
		return result, Fail("WORKSPACE_VOLUME_STATUS_UNKNOWN")
	}
}

// EnsureVolume can be retried after an ambiguous create response. Once a volume
// UID is recorded, a missing or replaced claim must never produce an empty volume.
func (s KubernetesStorage) EnsureVolume(ctx context.Context, token []byte, w workspace.Workspace) (PersistentVolumeClaim, error) {
	var empty PersistentVolumeClaim
	desired, err := s.desiredClaim(w)
	if err != nil {
		return empty, err
	}
	client, err := s.Config.Client()
	if err != nil || len(bytes.TrimSpace(token)) == 0 {
		return empty, Fail("WORKSPACE_KUBERNETES_UNAVAILABLE")
	}
	defer client.CloseIdleConnections()
	base := strings.TrimRight(s.Config.Endpoint, "/") + "/api/v1/namespaces/" + s.Config.Namespace + "/persistentvolumeclaims"
	request := func(method, target string, body []byte) (volumeClaimObject, int, error) {
		var obj volumeClaimObject
		req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
		if err != nil {
			return obj, 0, Fail("WORKSPACE_KUBERNETES_UNAVAILABLE")
		}
		req.Header.Set("Authorization", "Bearer "+string(bytes.TrimSpace(token)))
		req.Header.Set("Content-Type", "application/json")
		res, err := client.Do(req)
		if err != nil {
			return obj, 0, Fail("WORKSPACE_KUBERNETES_UNAVAILABLE")
		}
		defer res.Body.Close()
		switch res.StatusCode {
		case http.StatusOK, http.StatusCreated:
			if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&obj); err != nil {
				return obj, res.StatusCode, Fail("WORKSPACE_VOLUME_RESPONSE_INVALID")
			}
		case http.StatusNotFound, http.StatusConflict:
			// The caller decides whether a missing or concurrent claim is expected.
		case http.StatusForbidden, http.StatusUnauthorized:
			return obj, res.StatusCode, Fail("WORKSPACE_KUBERNETES_ACCESS_DENIED")
		default:
			return obj, res.StatusCode, Fail("WORKSPACE_VOLUME_REQUEST_FAILED")
		}
		return obj, res.StatusCode, nil
	}
	path := base + "/" + desired.Metadata.Name
	current, status, err := request(http.MethodGet, path, nil)
	if err != nil {
		return empty, err
	}
	if status == http.StatusNotFound {
		if w.Runtime.VolumeUID != "" || w.Runtime.CodeReady || w.Runtime.VolumeReady {
			return empty, Fail("WORKSPACE_VOLUME_MISSING")
		}
		body, err := json.Marshal(desired)
		if err != nil {
			return empty, err
		}
		current, status, err = request(http.MethodPost, base, body)
		if err != nil {
			return empty, err
		}
		if status == http.StatusConflict {
			current, status, err = request(http.MethodGet, path, nil)
			if err != nil {
				return empty, err
			}
		}
	}
	if status != http.StatusOK && status != http.StatusCreated {
		return empty, Fail("WORKSPACE_VOLUME_REQUEST_FAILED")
	}
	return validateVolumeClaim(current, desired, w.Runtime.VolumeUID)
}
