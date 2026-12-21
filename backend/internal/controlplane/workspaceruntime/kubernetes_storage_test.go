package workspaceruntime

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/workspace"
)

func storageFixture(t *testing.T, handler http.HandlerFunc) KubernetesStorage {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	return KubernetesStorage{
		Config: credential.KubeConfig{
			Endpoint: server.URL, Namespace: "rock-development",
			CAPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})),
		},
		StorageClass: "workspace-storage", SizeGi: 10,
	}
}

func TestKubernetesVolumeCreateAndReuse(t *testing.T) {
	w := workspace.Workspace{ID: uuid.New(), TeamID: uuid.New(), ProjectID: uuid.New(), OwnerUserID: uuid.New(), SourceBranch: "main"}
	other := w
	other.ID, other.OwnerUserID = uuid.New(), uuid.New()
	const prefix = "/api/v1/namespaces/rock-development/persistentvolumeclaims"
	claims := map[string]volumeClaimObject{}
	var creates atomic.Int32
	storage := storageFixture(t, func(out http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer workspace-token", r.Header.Get("Authorization"))
		switch r.Method {
		case http.MethodPost:
			assert.Equal(t, prefix, r.URL.Path)
			var claim volumeClaimObject
			if err := json.NewDecoder(r.Body).Decode(&claim); err != nil {
				out.WriteHeader(http.StatusBadRequest)
				return
			}
			assert.Equal(t, "PersistentVolumeClaim", claim.Kind)
			assert.Equal(t, "10Gi", claim.Spec.Resources.Requests["storage"])
			assert.Empty(t, claim.Metadata.OwnerReferences)
			claim.Metadata.UID = uuid.NewString()
			claim.Status.Phase = "Pending"
			claims[prefix+"/"+claim.Metadata.Name] = claim
			creates.Add(1)
			out.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(out).Encode(claim)
		case http.MethodGet:
			claim, ok := claims[r.URL.Path]
			if !ok {
				out.WriteHeader(http.StatusNotFound)
				return
			}
			claim.Status.Phase = "Bound"
			_ = json.NewEncoder(out).Encode(claim)
		default:
			t.Errorf("unexpected volume mutation: %s", r.Method)
			out.WriteHeader(http.StatusMethodNotAllowed)
		}
	})
	token := []byte("workspace-token")
	ctx := context.Background()
	first, err := storage.EnsureVolume(ctx, token, w)
	require.NoError(t, err)
	require.False(t, first.Bound, "a pending claim does not establish volume readiness")
	second, err := storage.EnsureVolume(ctx, token, other)
	require.NoError(t, err)
	require.NotEqual(t, first.Name, second.Name)
	require.NotEqual(t, first.UID, second.UID)
	w.Runtime = workspace.Runtime{Backend: "kubernetes", Namespace: "rock-development", VolumeName: first.Name, VolumeUID: first.UID}
	resumed, err := storage.EnsureVolume(ctx, token, w)
	require.NoError(t, err)
	require.True(t, resumed.Bound)
	require.Equal(t, first.UID, resumed.UID)
	require.EqualValues(t, 2, creates.Load())
}

func TestKubernetesVolumeRejectsUnsafeChanges(t *testing.T) {
	for _, scenario := range []string{"missing", "replacement", "foreign-owner", "foreign-team", "wrong-class", "wrong-size", "wrong-mode", "deleting", "owned-by-pod", "data-source", "lost", "denied", "unavailable"} {
		t.Run(scenario, func(t *testing.T) {
			w := workspace.Workspace{ID: uuid.New(), TeamID: uuid.New(), ProjectID: uuid.New(), OwnerUserID: uuid.New()}
			w.Runtime = workspace.Runtime{Backend: "kubernetes", VolumeUID: "original-uid"}
			var claim volumeClaimObject
			var mutations atomic.Int32
			storage := storageFixture(t, func(out http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					mutations.Add(1)
					out.WriteHeader(http.StatusMethodNotAllowed)
					return
				}
				switch scenario {
				case "missing":
					out.WriteHeader(http.StatusNotFound)
				case "denied":
					out.WriteHeader(http.StatusForbidden)
				case "unavailable":
					out.WriteHeader(http.StatusServiceUnavailable)
				default:
					_ = json.NewEncoder(out).Encode(claim)
				}
			})
			claim, err := storage.desiredClaim(w)
			require.NoError(t, err)
			claim.Metadata.UID = w.Runtime.VolumeUID
			claim.Status.Phase = "Bound"
			code := "WORKSPACE_RESOURCE_CONFLICT"
			switch scenario {
			case "missing":
				code = "WORKSPACE_VOLUME_MISSING"
			case "replacement":
				claim.Metadata.UID = "replacement-uid"
			case "foreign-owner":
				claim.Metadata.Labels["rock.dev/owner-id"] = uuid.NewString()
			case "foreign-team":
				claim.Metadata.Labels["rock.dev/team-id"] = uuid.NewString()
			case "wrong-class":
				claim.Spec.StorageClassName = "foreign"
				code = "WORKSPACE_STORAGE_CONFIGURATION_CONFLICT"
			case "wrong-size":
				claim.Spec.Resources.Requests["storage"] = "20Gi"
				code = "WORKSPACE_STORAGE_CONFIGURATION_CONFLICT"
			case "wrong-mode":
				claim.Spec.VolumeMode = "Block"
				code = "WORKSPACE_STORAGE_CONFIGURATION_CONFLICT"
			case "deleting":
				stamp := "2026-12-20T10:00:00Z"
				claim.Metadata.DeletionTimestamp = &stamp
			case "owned-by-pod":
				claim.Metadata.OwnerReferences = []json.RawMessage{json.RawMessage(`{"kind":"Pod"}`)}
			case "data-source":
				source := json.RawMessage(`{"kind":"PersistentVolumeClaim","name":"foreign"}`)
				claim.Spec.DataSource = &source
				code = "WORKSPACE_STORAGE_CONFIGURATION_CONFLICT"
			case "lost":
				claim.Status.Phase = "Lost"
				code = "WORKSPACE_VOLUME_LOST"
			case "denied":
				code = "WORKSPACE_KUBERNETES_ACCESS_DENIED"
			case "unavailable":
				code = "WORKSPACE_VOLUME_REQUEST_FAILED"
			}
			_, err = storage.EnsureVolume(context.Background(), []byte("token"), w)
			require.EqualError(t, err, code)
			require.Zero(t, mutations.Load())
		})
	}
}

func TestKubernetesVolumeConcurrentCreateAndRetry(t *testing.T) {
	for _, scenario := range []string{"conflict", "lost-response"} {
		t.Run(scenario, func(t *testing.T) {
			w := workspace.Workspace{ID: uuid.New(), TeamID: uuid.New(), ProjectID: uuid.New(), OwnerUserID: uuid.New()}
			var stored volumeClaimObject
			var creates atomic.Int32
			storage := storageFixture(t, func(out http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					if stored.Metadata.UID == "" {
						out.WriteHeader(http.StatusNotFound)
						return
					}
					_ = json.NewEncoder(out).Encode(stored)
					return
				}
				assert.Equal(t, http.MethodPost, r.Method)
				if err := json.NewDecoder(r.Body).Decode(&stored); err != nil {
					out.WriteHeader(http.StatusBadRequest)
					return
				}
				stored.Metadata.UID, stored.Status.Phase = "created-uid", "Pending"
				creates.Add(1)
				if scenario == "conflict" {
					out.WriteHeader(http.StatusConflict)
				} else {
					out.WriteHeader(http.StatusServiceUnavailable)
				}
			})
			claim, err := storage.EnsureVolume(context.Background(), []byte("token"), w)
			if scenario == "lost-response" {
				require.EqualError(t, err, "WORKSPACE_VOLUME_REQUEST_FAILED")
				claim, err = storage.EnsureVolume(context.Background(), []byte("token"), w)
			}
			require.NoError(t, err)
			require.Equal(t, "created-uid", claim.UID)
			require.EqualValues(t, 1, creates.Load())
		})
	}
}

func TestKubernetesVolumeRejectsDockerAndInvalidConfig(t *testing.T) {
	w := workspace.Workspace{ID: uuid.New(), TeamID: uuid.New(), ProjectID: uuid.New(), OwnerUserID: uuid.New()}
	storage := KubernetesStorage{Config: credential.KubeConfig{Namespace: "dev"}, StorageClass: "standard", SizeGi: 10}
	w.Runtime.Backend = "docker"
	_, err := storage.EnsureVolume(context.Background(), nil, w)
	require.EqualError(t, err, "WORKSPACE_RESOURCE_CONFLICT")
	w.Runtime.Backend = ""
	storage.StorageClass = "bad/class"
	_, err = storage.EnsureVolume(context.Background(), nil, w)
	require.EqualError(t, err, "WORKSPACE_STORAGE_CONFIGURATION_INVALID")
}
