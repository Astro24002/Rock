package workspaceruntime

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/devenvironment"
	"rock/internal/controlplane/workspace"
)

type workspaceCluster struct {
	mu                     sync.Mutex
	volume                 volumeClaimObject
	pod                    kubePod
	preparation            kubePod
	secrets                map[string]kubeSecret
	sshConfig              kubeSSHConfig
	sshConfigCreates       int
	sshConfigUpdates       int
	sshConfigDeletes       int
	loseSSHConfigCreate    bool
	preparationCreates     int
	preparationFailed      bool
	policy                 kubeNetworkPolicy
	volumeCreates          int
	podCreates             int
	podDeletes             int
	policyCreates          int
	policyDeletes          int
	networkDenied          bool
	baselineMissing        bool
	baselinePermissive     bool
	deleteConflict         bool
	loseCreate, loseDelete bool
	pendingDeletion        bool
	deletionReads          int
}

func (c *workspaceCluster) serve(t *testing.T, out http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	defer c.mu.Unlock()
	assert.Equal(t, "Bearer token", r.Header.Get("Authorization"))
	const prefix = "/api/v1/namespaces/rock-development/"
	const policyPrefix = "/apis/networking.k8s.io/v1/namespaces/rock-development/networkpolicies"
	if strings.HasPrefix(r.URL.Path, policyPrefix) {
		if c.networkDenied {
			out.WriteHeader(http.StatusForbidden)
			return
		}
		if r.URL.Path == policyPrefix+"/"+baselinePolicyName {
			assert.Equal(t, http.MethodGet, r.Method)
			if c.baselineMissing {
				out.WriteHeader(http.StatusNotFound)
				return
			}
			var baseline kubeNetworkPolicy
			baseline.APIVersion, baseline.Kind = "networking.k8s.io/v1", "NetworkPolicy"
			baseline.Metadata.Name, baseline.Metadata.Namespace, baseline.Metadata.UID = baselinePolicyName, "rock-development", "baseline-uid"
			baseline.Spec = map[string]any{"podSelector": map[string]any{}, "policyTypes": []string{"Ingress", "Egress"}}
			if c.baselinePermissive {
				baseline.Spec["ingress"] = []map[string]any{{}}
			}
			_ = json.NewEncoder(out).Encode(baseline)
			return
		}
		switch r.Method {
		case http.MethodPost:
			assert.Equal(t, policyPrefix, r.URL.Path)
			if err := json.NewDecoder(r.Body).Decode(&c.policy); err != nil {
				out.WriteHeader(http.StatusBadRequest)
				return
			}
			assert.Equal(t, c.volume.Metadata.UID, c.policy.Metadata.Annotations[claimAnnotation])
			c.policy.Metadata.UID = uuid.NewString()
			c.policyCreates++
			out.WriteHeader(http.StatusCreated)
		case http.MethodGet:
			if c.policy.Metadata.UID == "" {
				out.WriteHeader(http.StatusNotFound)
				return
			}
			assert.Equal(t, policyPrefix+"/"+c.policy.Metadata.Name, r.URL.Path)
		case http.MethodDelete:
			var options struct{ Preconditions struct{ UID string } }
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&options))
			assert.Equal(t, c.policy.Metadata.UID, options.Preconditions.UID)
			assert.Empty(t, c.pod.Metadata.UID, "remove network policy only after Pod termination")
			c.policy = kubeNetworkPolicy{}
			c.policyDeletes++
			out.WriteHeader(http.StatusOK)
			return
		default:
			t.Errorf("unexpected NetworkPolicy request %s", r.Method)
			out.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		_ = json.NewEncoder(out).Encode(c.policy)
		return
	}
	if strings.HasPrefix(r.URL.Path, prefix+"persistentvolumeclaims") {
		switch r.Method {
		case http.MethodPost:
			assert.Equal(t, prefix+"persistentvolumeclaims", r.URL.Path)
			if err := json.NewDecoder(r.Body).Decode(&c.volume); err != nil {
				out.WriteHeader(http.StatusBadRequest)
				return
			}
			c.volume.Metadata.UID = uuid.NewString()
			c.volume.Status.Phase = "Pending"
			c.volumeCreates++
			out.WriteHeader(http.StatusCreated)
		case http.MethodGet:
			if c.volume.Metadata.UID == "" {
				out.WriteHeader(http.StatusNotFound)
				return
			}
			assert.Equal(t, prefix+"persistentvolumeclaims/"+c.volume.Metadata.Name, r.URL.Path)
			if c.pod.Metadata.UID != "" || c.preparation.Metadata.UID != "" {
				c.volume.Status.Phase = "Bound"
			}
		default:
			t.Errorf("unexpected PVC mutation %s", r.Method)
			out.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		_ = json.NewEncoder(out).Encode(c.volume)
		return
	}
	if strings.HasPrefix(r.URL.Path, prefix+"secrets") {
		name := strings.TrimPrefix(r.URL.Path, prefix+"secrets/")
		switch r.Method {
		case http.MethodPost:
			var secret kubeSecret
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&secret))
			assert.Equal(t, c.volume.Metadata.UID, secret.Metadata.Annotations[claimAnnotation])
			secret.Metadata.UID = uuid.NewString()
			if c.secrets == nil {
				c.secrets = make(map[string]kubeSecret)
			}
			c.secrets[secret.Metadata.Name] = secret
			out.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(out).Encode(secret)
		case http.MethodGet:
			if secret, ok := c.secrets[name]; ok {
				_ = json.NewEncoder(out).Encode(secret)
			} else {
				out.WriteHeader(http.StatusNotFound)
			}
		case http.MethodDelete:
			var options struct{ Preconditions struct{ UID string } }
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&options))
			assert.Equal(t, c.secrets[name].Metadata.UID, options.Preconditions.UID)
			assert.Empty(t, c.pod.Metadata.UID)
			assert.Empty(t, c.preparation.Metadata.UID)
			delete(c.secrets, name)
		default:
			out.WriteHeader(http.StatusMethodNotAllowed)
		}
		return
	}
	if strings.HasPrefix(r.URL.Path, prefix+"configmaps") {
		switch r.Method {
		case http.MethodPost:
			assert.Empty(t, c.sshConfig.Metadata.UID)
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&c.sshConfig))
			assert.Equal(t, c.volume.Metadata.UID, c.sshConfig.Metadata.Annotations[claimAnnotation])
			c.sshConfig.Metadata.UID, c.sshConfig.Metadata.ResourceVersion = uuid.NewString(), "1"
			c.sshConfigCreates++
			if c.loseSSHConfigCreate {
				c.loseSSHConfigCreate = false
				out.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			out.WriteHeader(http.StatusCreated)
		case http.MethodGet:
			if c.sshConfig.Metadata.UID == "" {
				out.WriteHeader(http.StatusNotFound)
				return
			}
			assert.Equal(t, prefix+"configmaps/"+c.sshConfig.Metadata.Name, r.URL.Path)
		case http.MethodPut:
			var next kubeSSHConfig
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&next))
			assert.Equal(t, c.sshConfig.Metadata.UID, next.Metadata.UID)
			assert.Equal(t, c.sshConfig.Metadata.ResourceVersion, next.Metadata.ResourceVersion)
			next.Metadata.ResourceVersion = uuid.NewString()
			c.sshConfig = next
			c.sshConfigUpdates++
		case http.MethodDelete:
			var options struct{ Preconditions struct{ UID string } }
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&options))
			assert.Equal(t, c.sshConfig.Metadata.UID, options.Preconditions.UID)
			assert.Empty(t, c.pod.Metadata.UID)
			c.sshConfig = kubeSSHConfig{}
			c.sshConfigDeletes++
			return
		default:
			out.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		_ = json.NewEncoder(out).Encode(c.sshConfig)
		return
	}
	if !strings.HasPrefix(r.URL.Path, prefix+"pods") {
		out.WriteHeader(http.StatusNotFound)
		return
	}
	if strings.HasSuffix(r.URL.Path, "-prepare") {
		if c.preparation.Metadata.UID == "" {
			out.WriteHeader(http.StatusNotFound)
			return
		}
		if r.Method == http.MethodDelete {
			var options struct{ Preconditions struct{ UID string } }
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&options))
			assert.Equal(t, c.preparation.Metadata.UID, options.Preconditions.UID)
			c.preparation = kubePod{}
			return
		}
		assert.Equal(t, http.MethodGet, r.Method)
		_ = json.NewEncoder(out).Encode(c.preparation)
		return
	}
	switch r.Method {
	case http.MethodPost:
		assert.Equal(t, prefix+"pods", r.URL.Path)
		assert.NotEmpty(t, c.policy.Metadata.UID, "network policy must exist before Pod creation")
		if c.pod.Metadata.UID != "" {
			out.WriteHeader(http.StatusConflict)
			return
		}
		var desired kubePod
		if err := json.NewDecoder(r.Body).Decode(&desired); err != nil {
			out.WriteHeader(http.StatusBadRequest)
			return
		}
		if desired.Metadata.Labels[resourceRoleLabel] == gitPreparationRole {
			assert.NotEmpty(t, c.secrets[c.volume.Metadata.Name+"-git"].Metadata.UID)
			assert.Empty(t, desired.Spec.ImagePullSecrets)
			assert.Equal(t, kubePrivateGitPreparation, desired.Spec.Containers[0].Args[0])
			desired.Metadata.UID = uuid.NewString()
			desired.Status.Phase = "Succeeded"
			if c.preparationFailed {
				desired.Status.Phase = "Failed"
			}
			c.preparation = desired
			c.preparationCreates++
			out.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(out).Encode(desired)
			return
		}
		assert.Empty(t, c.preparation.Metadata.UID)
		assert.NotContains(t, c.secrets, c.volume.Metadata.Name+"-git")
		c.pod = desired
		assert.Equal(t, c.volume.Metadata.UID, c.pod.Metadata.Annotations[claimAnnotation])
		assert.Equal(t, c.volume.Metadata.Name, c.pod.Metadata.Name)
		c.pod.Metadata.UID = uuid.NewString()
		c.pod.Status.Phase = "Running"
		c.pod.Status.PodIP = "10.20.30.40"
		c.pod.Status.Conditions = []kubePodCondition{{Type: "Initialized", Status: "True"}, {Type: "Ready", Status: "True"}}
		c.podCreates++
		if c.loseCreate {
			c.loseCreate = false
			out.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		out.WriteHeader(http.StatusCreated)
	case http.MethodGet:
		if c.pendingDeletion {
			c.deletionReads++
			if c.deletionReads > 1 {
				c.pod = kubePod{}
				c.pendingDeletion = false
			}
		}
		if c.pod.Metadata.UID == "" {
			out.WriteHeader(http.StatusNotFound)
			return
		}
		assert.Equal(t, prefix+"pods/"+c.pod.Metadata.Name, r.URL.Path)
	case http.MethodDelete:
		assert.Equal(t, prefix+"pods/"+c.pod.Metadata.Name, r.URL.Path)
		var options struct {
			Preconditions struct{ UID string }
		}
		if err := json.NewDecoder(r.Body).Decode(&options); err != nil {
			out.WriteHeader(http.StatusBadRequest)
			return
		}
		assert.NotEmpty(t, options.Preconditions.UID)
		if c.deleteConflict || options.Preconditions.UID != c.pod.Metadata.UID {
			out.WriteHeader(http.StatusConflict)
			return
		}
		c.podDeletes++
		if c.loseDelete {
			c.pod = kubePod{}
			c.loseDelete = false
			out.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		stamp := "2026-12-20T10:00:00Z"
		c.pod.Metadata.DeletionTimestamp = &stamp
		c.pendingDeletion, c.deletionReads = true, 0
		out.WriteHeader(http.StatusAccepted)
		return
	default:
		t.Errorf("unexpected Pod request %s", r.Method)
		out.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	_ = json.NewEncoder(out).Encode(c.pod)
}

func kubeRuntimeFixture(t *testing.T) (*Kubernetes, *workspaceCluster, Input) {
	t.Helper()
	cluster := &workspaceCluster{}
	storage := storageFixture(t, func(out http.ResponseWriter, r *http.Request) { cluster.serve(t, out, r) })
	k := &Kubernetes{Storage: storage, Token: []byte("token"), PreparationImage: "git-helper@sha256:" + strings.Repeat("a", 64), ReadyTimeout: time.Second, pollInterval: time.Millisecond}
	k.Network = KubernetesNetwork{
		AccessNamespace: "rock-system", DNSNamespace: "kube-system", DNSLabels: map[string]string{"k8s-app": "kube-dns"},
		HTTPSCIDRs: []string{"192.0.2.10/32"}, PodCIDRs: []string{"10.20.0.0/16"}, ProtectedCIDRs: []string{"10.0.0.0/8", "172.16.0.0/12"},
	}
	k.probe = func(_ context.Context, ide, ssh string) int {
		assert.Equal(t, "http://10.20.30.40:8080/healthz", ide)
		assert.Equal(t, "10.20.30.40:2222", ssh)
		return 0
	}
	now := time.Now().UTC()
	w := workspace.Workspace{
		ID: uuid.New(), TeamID: uuid.New(), ProjectID: uuid.New(), OwnerUserID: uuid.New(), Name: "rock-project-user-workspace",
		SourceBranch: "main", SourceCommit: strings.Repeat("c", 40), WorkBranch: "work/test", ImageReference: "ide@sha256:" + strings.Repeat("b", 64),
		Status: workspace.StatusProvisioning, Version: 1, CreatedAt: now, UpdatedAt: now,
	}
	return k, cluster, Input{Workspace: w, RepositoryURL: "https://example.org/test.git", Configuration: devenvironment.Configuration{ImageReference: w.ImageReference, SSHPort: 2222}}
}

// Runs the actual Worker entry point and records the externally observed state.
type kubeWorkerStore struct {
	in    Input
	claim Claim
	code  string
}

func (s *kubeWorkerStore) ClaimWorkspaceRuntime(context.Context, time.Time, time.Duration) (Claim, error) {
	return s.claim, nil
}
func (s *kubeWorkerStore) LoadWorkspaceRuntime(context.Context, Claim) (Input, error) {
	return s.in, nil
}
func (s *kubeWorkerStore) RenewWorkspaceRuntime(context.Context, Claim, time.Time, time.Duration) error {
	return nil
}
func (s *kubeWorkerStore) ObserveWorkspaceRuntime(_ context.Context, _ Claim, runtime workspace.Runtime, _ time.Time) error {
	s.in.Workspace.Runtime = runtime
	return nil
}
func (s *kubeWorkerStore) FinishWorkspaceRuntime(_ context.Context, _ Claim, runtime workspace.Runtime, code string, _ time.Time) error {
	s.in.Workspace.Runtime, s.code = runtime, code
	return nil
}

func TestKubernetesWorkerPauseResumeRecycle(t *testing.T) {
	k, cluster, in := kubeRuntimeFixture(t)
	store := &kubeWorkerStore{in: in}
	worker := Worker{Store: store, Provider: k}
	run := func(action workspace.Action) workspace.Runtime {
		store.claim = Claim{WorkspaceID: in.Workspace.ID, Action: action, Token: uuid.New(), MessageID: uuid.New()}
		require.NoError(t, worker.RunOnce(context.Background()))
		require.Empty(t, store.code)
		return store.in.Workspace.Runtime
	}
	first := run(workspace.ActionCreate)
	require.Equal(t, "ready", first.Phase)
	require.True(t, first.VolumeReady && first.CodeReady && first.IDEReady && first.SSHReady)
	cluster.mu.Lock()
	assert.Equal(t, kubePrepareRepository, cluster.pod.Spec.InitContainers[0].Args[0])
	assert.Equal(t, in.Workspace.ImageReference, cluster.pod.Spec.Containers[0].Image)
	assert.Equal(t, k.PreparationImage, cluster.pod.Spec.InitContainers[0].Image)
	assert.False(t, *cluster.pod.Spec.AutomountServiceAccountToken)
	assert.Equal(t, "data", cluster.pod.Spec.Containers[0].VolumeMounts[0]["subPath"])
	cluster.mu.Unlock()
	paused := run(workspace.ActionPause)
	require.Empty(t, paused.InstanceID)
	require.Equal(t, first.VolumeUID, paused.VolumeUID)
	require.False(t, paused.IDEReady || paused.SSHReady)
	resumed := run(workspace.ActionResume)
	require.Equal(t, first.VolumeUID, resumed.VolumeUID)
	require.NotEqual(t, first.InstanceID, resumed.InstanceID)
	cluster.mu.Lock()
	assert.Equal(t, kubeCheckRepository, cluster.pod.Spec.InitContainers[0].Args[0])
	assert.Equal(t, true, cluster.pod.Spec.InitContainers[0].VolumeMounts[0]["readOnly"])
	cluster.mu.Unlock()
	final := run(workspace.ActionRecycle)
	require.Equal(t, "recycled", final.Phase)
	require.Equal(t, first.VolumeUID, final.VolumeUID)
	require.Equal(t, first.NetworkPolicyUID, final.NetworkPolicyUID)
	cluster.mu.Lock()
	defer cluster.mu.Unlock()
	require.Equal(t, 1, cluster.volumeCreates)
	require.Equal(t, 2, cluster.podCreates)
	require.Equal(t, 2, cluster.podDeletes)
	require.Equal(t, 1, cluster.policyCreates)
	require.Equal(t, 1, cluster.policyDeletes)
	require.Empty(t, cluster.pod.Metadata.UID)
	require.Equal(t, first.VolumeUID, cluster.volume.Metadata.UID)
}

func TestKubernetesRetryAfterAmbiguousPodMutations(t *testing.T) {
	k, cluster, in := kubeRuntimeFixture(t)
	cluster.loseCreate, cluster.loseDelete = true, true
	observe := func(value workspace.Runtime) error { in.Workspace.Runtime = value; return nil }
	_, err := k.Provision(context.Background(), in, observe)
	require.EqualError(t, err, "WORKSPACE_POD_REQUEST_FAILED")
	first, err := k.Provision(context.Background(), in, observe)
	require.NoError(t, err)
	_, err = k.ChangeLifecycle(context.Background(), in, workspace.ActionPause, observe)
	require.EqualError(t, err, "WORKSPACE_POD_REQUEST_FAILED")
	stopped, err := k.ChangeLifecycle(context.Background(), in, workspace.ActionPause, observe)
	require.NoError(t, err)
	require.Equal(t, first.VolumeUID, stopped.VolumeUID)
	require.Empty(t, stopped.InstanceID)
	cluster.mu.Lock()
	defer cluster.mu.Unlock()
	require.Equal(t, 1, cluster.volumeCreates)
	require.Equal(t, 1, cluster.podCreates)
	require.Equal(t, 1, cluster.podDeletes)
}

func TestKubernetesRejectsForeignPodAndReplacementBeforeDelete(t *testing.T) {
	for _, scenario := range []string{"owner", "uid", "volume", "uid-precondition"} {
		t.Run(scenario, func(t *testing.T) {
			k, cluster, in := kubeRuntimeFixture(t)
			observe := func(value workspace.Runtime) error { in.Workspace.Runtime = value; return nil }
			_, err := k.Provision(context.Background(), in, observe)
			require.NoError(t, err)
			cluster.mu.Lock()
			switch scenario {
			case "owner":
				cluster.pod.Metadata.Labels["rock.dev/owner-id"] = uuid.NewString()
			case "uid":
				cluster.pod.Metadata.UID = uuid.NewString()
			case "volume":
				cluster.pod.Metadata.Annotations[claimAnnotation] = uuid.NewString()
			case "uid-precondition":
				cluster.deleteConflict = true
			}
			cluster.mu.Unlock()
			_, err = k.ChangeLifecycle(context.Background(), in, workspace.ActionRecycle, observe)
			require.EqualError(t, err, "WORKSPACE_RESOURCE_CONFLICT")
			cluster.mu.Lock()
			defer cluster.mu.Unlock()
			require.Zero(t, cluster.podDeletes)
		})
	}
}

func TestKubernetesStopsBeforeCreatingPodWhenObservationFails(t *testing.T) {
	k, cluster, in := kubeRuntimeFixture(t)
	_, err := k.Provision(context.Background(), in, func(value workspace.Runtime) error {
		if value.VolumeUID != "" {
			return ErrLeaseLost
		}
		return nil
	})
	require.ErrorIs(t, err, ErrLeaseLost)
	cluster.mu.Lock()
	defer cluster.mu.Unlock()
	require.Equal(t, 1, cluster.volumeCreates)
	require.Zero(t, cluster.podCreates)
}

func TestKubernetesReadinessRequiresBothServices(t *testing.T) {
	k, cluster, in := kubeRuntimeFixture(t)
	k.ReadyTimeout = 80 * time.Millisecond
	k.probe = func(context.Context, string, string) int { return 2 }
	value, err := k.Provision(context.Background(), in, func(workspace.Runtime) error { return nil })
	require.Error(t, err)
	require.False(t, value.SSHReady)
	require.NotEqual(t, "ready", value.Phase)
	cluster.mu.Lock()
	defer cluster.mu.Unlock()
	require.Equal(t, 1, cluster.podCreates)
}

func TestKubernetesNetworkFailureBlocksPodCreation(t *testing.T) {
	for _, scenario := range []string{"denied", "overlap", "same-namespace", "missing-dns-selector", "missing-baseline", "permissive-baseline"} {
		t.Run(scenario, func(t *testing.T) {
			k, cluster, in := kubeRuntimeFixture(t)
			want := "WORKSPACE_NETWORK_CONFIGURATION_INVALID"
			switch scenario {
			case "denied":
				cluster.networkDenied = true
				want = "WORKSPACE_KUBERNETES_ACCESS_DENIED"
			case "overlap":
				k.Network.HTTPSCIDRs = []string{"10.20.0.0/16"}
			case "same-namespace":
				k.Network.AccessNamespace = k.Storage.Config.Namespace
			case "missing-dns-selector":
				k.Network.DNSLabels = nil
			case "missing-baseline":
				cluster.baselineMissing = true
				want = "WORKSPACE_NETWORK_BASELINE_MISSING"
			case "permissive-baseline":
				cluster.baselinePermissive = true
				want = "WORKSPACE_NETWORK_BASELINE_INVALID"
			}
			_, err := k.Provision(context.Background(), in, func(workspace.Runtime) error { return nil })
			require.EqualError(t, err, want)
			cluster.mu.Lock()
			defer cluster.mu.Unlock()
			require.Zero(t, cluster.podCreates)
			if scenario != "denied" {
				require.Zero(t, cluster.volumeCreates)
			}
		})
	}
}

func TestKubernetesHealthObservationDoesNotRepairNetwork(t *testing.T) {
	k, cluster, in := kubeRuntimeFixture(t)
	observe := func(value workspace.Runtime) error { in.Workspace.Runtime = value; return nil }
	_, err := k.Provision(context.Background(), in, observe)
	require.NoError(t, err)
	healthy := k.CheckHealth(context.Background(), in)
	require.Equal(t, "healthy", healthy.Health.Status)
	cluster.mu.Lock()
	cluster.policy = kubeNetworkPolicy{}
	cluster.mu.Unlock()
	unknown := k.CheckHealth(context.Background(), in)
	require.Equal(t, "unknown", unknown.Health.Status)
	require.Equal(t, "WORKSPACE_NETWORK_MISSING", unknown.Health.ErrorCode)
	require.False(t, unknown.IDEReady || unknown.SSHReady)
	cluster.mu.Lock()
	defer cluster.mu.Unlock()
	require.Equal(t, 1, cluster.policyCreates)
	require.Equal(t, 1, cluster.podCreates)
}

func TestKubernetesAccessChecksLivePodIdentity(t *testing.T) {
	k, cluster, in := kubeRuntimeFixture(t)
	observe := func(value workspace.Runtime) error { in.Workspace.Runtime = value; return nil }
	_, err := k.Provision(context.Background(), in, observe)
	require.NoError(t, err)
	in.Workspace.Status = workspace.StatusReady
	address, err := k.ResolveAddress(context.Background(), in.Workspace, in.Configuration)
	require.NoError(t, err)
	require.Equal(t, "10.20.30.40", address)
	cluster.mu.Lock()
	cluster.pod.Status.PodIP = "192.0.2.10"
	cluster.mu.Unlock()
	_, err = k.ResolveAddress(context.Background(), in.Workspace, in.Configuration)
	require.EqualError(t, err, "WORKSPACE_POD_ADDRESS_INVALID")
	cluster.mu.Lock()
	cluster.pod.Status.PodIP = "10.20.30.40"
	cluster.pod.Metadata.UID = uuid.NewString()
	cluster.mu.Unlock()
	_, err = k.ResolveAddress(context.Background(), in.Workspace, in.Configuration)
	require.EqualError(t, err, "WORKSPACE_RESOURCE_CONFLICT")
	cluster.mu.Lock()
	defer cluster.mu.Unlock()
	require.Equal(t, 1, cluster.volumeCreates)
	require.Equal(t, 1, cluster.policyCreates)
	require.Equal(t, 1, cluster.podCreates)
}

func TestKubernetesResumeRejectsNetworkPolicyDrift(t *testing.T) {
	for _, scenario := range []string{"missing", "replaced", "egress-changed"} {
		t.Run(scenario, func(t *testing.T) {
			k, cluster, in := kubeRuntimeFixture(t)
			observe := func(value workspace.Runtime) error { in.Workspace.Runtime = value; return nil }
			_, err := k.Provision(context.Background(), in, observe)
			require.NoError(t, err)
			_, err = k.ChangeLifecycle(context.Background(), in, workspace.ActionPause, observe)
			require.NoError(t, err)
			cluster.mu.Lock()
			want := "WORKSPACE_RESOURCE_CONFLICT"
			switch scenario {
			case "missing":
				cluster.policy = kubeNetworkPolicy{}
				want = "WORKSPACE_NETWORK_MISSING"
			case "replaced":
				cluster.policy.Metadata.UID = uuid.NewString()
			case "egress-changed":
				cluster.policy.Spec["egress"] = []any{map[string]any{}}
			}
			cluster.mu.Unlock()
			_, err = k.ChangeLifecycle(context.Background(), in, workspace.ActionResume, observe)
			require.EqualError(t, err, want)
			cluster.mu.Lock()
			defer cluster.mu.Unlock()
			require.Equal(t, 1, cluster.podCreates)
			require.Equal(t, 1, cluster.policyCreates)
		})
	}
}
