package workspaceruntime

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/workspace"
)

type kubeGitSource func(context.Context, Claim) (GitCredential, error)

func (f kubeGitSource) Load(ctx context.Context, claim Claim) (GitCredential, error) {
	return f(ctx, claim)
}

type kubeRegistrySource func(context.Context, Claim) (RegistryCredential, error)

func (f kubeRegistrySource) LoadWorkspace(ctx context.Context, claim Claim) (RegistryCredential, error) {
	return f(ctx, claim)
}

func bindKubeCredentials(in *Input) {
	git, registry, version, lease := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	in.Workspace.RepositoryCredentialID = &git
	in.Workspace.EnvironmentVersionID = &version
	in.Configuration.RegistryCredentialID = &registry
	in.Workspace.ImageReference = "registry.example.org/team/ide@sha256:" + strings.Repeat("b", 64)
	in.Configuration.ImageReference = in.Workspace.ImageReference
	in.Claim = Claim{WorkspaceID: in.Workspace.ID, Action: workspace.ActionCreate, Token: lease, MessageID: uuid.New()}
	in.AttemptID = lease
}

func TestKubernetesPrivateCredentialsLifecycle(t *testing.T) {
	k, cluster, in := kubeRuntimeFixture(t)
	bindKubeCredentials(&in)
	gitLoads, registryLoads := 0, 0
	gitSecret := []byte("private-git-canary")
	k.GitCredentials = kubeGitSource(func(_ context.Context, claim Claim) (GitCredential, error) {
		gitLoads++
		require.Equal(t, workspace.ActionCreate, claim.Action)
		return GitCredential{Username: "git", Secret: gitSecret}, nil
	})
	k.RegistryCredentials = kubeRegistrySource(func(_ context.Context, claim Claim) (RegistryCredential, error) {
		registryLoads++
		require.Equal(t, in.Claim, claim)
		return RegistryCredential{Endpoint: "https://registry.example.org", Username: "registry", Secret: []byte("private-pull-canary")}, nil
	})
	observe := func(value workspace.Runtime) error { in.Workspace.Runtime = value; return nil }
	first, err := k.Provision(context.Background(), in, observe)
	require.NoError(t, err)
	require.True(t, first.CodeReady)
	require.Empty(t, first.GitSecretUID)
	require.Empty(t, first.GitPreparationUID)
	require.NotEmpty(t, first.RegistrySecretUID)
	require.Equal(t, make([]byte, len(gitSecret)), gitSecret)
	cluster.mu.Lock()
	require.Len(t, cluster.secrets, 1)
	require.Equal(t, "kubernetes.io/dockerconfigjson", cluster.secrets[kubeSecretName(in.Workspace, registrySecretRole)].Type)
	require.Equal(t, kubeCheckRepository, cluster.pod.Spec.InitContainers[0].Args[0])
	require.Len(t, cluster.pod.Spec.Volumes, 1)
	require.Len(t, cluster.pod.Spec.ImagePullSecrets, 1)
	podJSON, err := json.Marshal(cluster.pod)
	require.NoError(t, err)
	require.NotContains(t, string(podJSON), "private-git-canary")
	require.NotContains(t, string(podJSON), "private-pull-canary")
	cluster.mu.Unlock()
	paused, err := k.ChangeLifecycle(context.Background(), in, workspace.ActionPause, observe)
	require.NoError(t, err)
	require.Empty(t, paused.RegistrySecretUID)
	in.Claim.Action = workspace.ActionResume
	resumed, err := k.ChangeLifecycle(context.Background(), in, workspace.ActionResume, observe)
	require.NoError(t, err)
	require.NotEqual(t, first.RegistrySecretUID, resumed.RegistrySecretUID)
	require.Equal(t, first.VolumeUID, resumed.VolumeUID)
	require.Equal(t, 1, gitLoads)
	require.Equal(t, 2, registryLoads)
	_, err = k.ChangeLifecycle(context.Background(), in, workspace.ActionRecycle, observe)
	require.NoError(t, err)
	cluster.mu.Lock()
	defer cluster.mu.Unlock()
	require.Empty(t, cluster.secrets)
	require.Equal(t, 1, cluster.preparationCreates)
	require.Equal(t, 2, cluster.podCreates)
}

func TestKubernetesPrivateGitFailureRemovesCredential(t *testing.T) {
	k, cluster, in := kubeRuntimeFixture(t)
	bindKubeCredentials(&in)
	cluster.preparationFailed = true
	k.GitCredentials = kubeGitSource(func(context.Context, Claim) (GitCredential, error) {
		return GitCredential{Username: "git", Secret: []byte("canary")}, nil
	})
	value, err := k.Provision(context.Background(), in, func(workspace.Runtime) error { return nil })
	require.EqualError(t, err, "WORKSPACE_CODE_PREPARATION_FAILED")
	require.Empty(t, value.GitSecretUID)
	require.Empty(t, value.GitPreparationUID)
	require.False(t, value.CodeReady)
	cluster.mu.Lock()
	defer cluster.mu.Unlock()
	require.Empty(t, cluster.secrets)
	require.Zero(t, cluster.podCreates)
}
