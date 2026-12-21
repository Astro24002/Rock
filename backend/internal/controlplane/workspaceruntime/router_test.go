package workspaceruntime

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/workspace"
)

type namedProvider string

func (p namedProvider) Provision(_ context.Context, _ Input, _ func(workspace.Runtime) error) (workspace.Runtime, error) {
	return workspace.Runtime{Backend: string(p)}, nil
}

func (p namedProvider) ChangeLifecycle(ctx context.Context, in Input, _ workspace.Action, observe func(workspace.Runtime) error) (workspace.Runtime, error) {
	return p.Provision(ctx, in, observe)
}

func TestRuntimeRouterPreservesBackend(t *testing.T) {
	router := RuntimeRouter{DefaultBackend: "kubernetes", Docker: namedProvider("docker"), Kubernetes: namedProvider("kubernetes")}
	for _, test := range []struct {
		stored workspace.Runtime
		want   string
	}{
		{workspace.Runtime{}, "kubernetes"},
		{workspace.Runtime{Backend: "docker"}, "docker"},
		{workspace.Runtime{InstanceID: "legacy-docker"}, "docker"},
		{workspace.Runtime{Backend: "kubernetes"}, "kubernetes"},
	} {
		in := Input{Workspace: workspace.Workspace{Runtime: test.stored}}
		value, err := router.Provision(context.Background(), in, nil)
		require.NoError(t, err)
		require.Equal(t, test.want, value.Backend)
		value, err = router.ChangeLifecycle(context.Background(), in, workspace.ActionPause, nil)
		require.NoError(t, err)
		require.Equal(t, test.want, value.Backend)
	}
	router.Kubernetes = nil
	_, err := router.Provision(context.Background(), Input{Workspace: workspace.Workspace{Runtime: workspace.Runtime{Backend: "kubernetes"}}}, nil)
	require.EqualError(t, err, "WORKSPACE_RUNTIME_UNAVAILABLE")
}

func TestLoadKubernetesOptionsStrict(t *testing.T) {
	doc := `{"namespace":"rock-development","storage_class":"storage","size_gi":10,"preparation_image":"git@sha256:` + strings.Repeat("a", 64) + `","network":{"access_namespace":"rock-system","dns_namespace":"kube-system","dns_labels":{"k8s-app":"kube-dns"},"https_cidrs":["192.0.2.10/32"],"pod_cidrs":["10.20.0.0/16"],"protected_cidrs":["10.0.0.0/8"]}}`
	path := filepath.Join(t.TempDir(), "workspace.json")
	require.NoError(t, os.WriteFile(path, []byte(doc), 0600))
	options, err := LoadKubernetesOptions(path)
	require.NoError(t, err)
	require.Equal(t, 10, options.SizeGi)
	for _, bad := range []string{doc + `{}`, strings.Replace(doc, `"size_gi"`, `"sizeGB"`, 1), strings.Replace(doc, `192.0.2.10/32`, `10.0.0.0/16`, 1)} {
		require.NoError(t, os.WriteFile(path, []byte(bad), 0600))
		_, err := LoadKubernetesOptions(path)
		require.Error(t, err)
	}
}
