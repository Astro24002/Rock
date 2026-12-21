package workspaceruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"

	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/devenvironment"
	"rock/internal/controlplane/workspace"
)

type KubernetesOptions struct {
	Namespace        string            `json:"namespace"`
	StorageClass     string            `json:"storage_class"`
	SizeGi           int               `json:"size_gi"`
	PreparationImage string            `json:"preparation_image"`
	Network          KubernetesNetwork `json:"network"`
}

func LoadKubernetesOptions(path string) (KubernetesOptions, error) {
	var options KubernetesOptions
	file, err := os.Open(path)
	if err != nil {
		return options, errors.New("read Kubernetes Workspace configuration")
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, 65537))
	if err != nil || len(data) > 65536 {
		return options, errors.New("invalid Kubernetes Workspace configuration size")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&options) != nil || decoder.Decode(new(any)) != io.EOF {
		return options, errors.New("invalid Kubernetes Workspace configuration")
	}
	if len(options.Namespace) > 63 || !storageClassSegment.MatchString(options.Namespace) ||
		!validStorageClass(options.StorageClass) || options.SizeGi <= 0 || !devenvironment.ValidImageReference(options.PreparationImage) {
		return options, errors.New("invalid Kubernetes Workspace storage or preparation image configuration")
	}
	return options, options.Network.validate(options.Namespace)
}

// PlatformKubernetes refreshes projected ServiceAccount credentials for each
// operation, rather than retaining a token that may expire during uptime.
type PlatformKubernetes struct {
	Options             KubernetesOptions
	GitCredentials      GitCredentialSource
	RegistryCredentials WorkspaceRegistryCredentialSource
}

func (p PlatformKubernetes) provider() (*Kubernetes, error) {
	config, token, err := credential.PlatformKubeConnection(p.Options.Namespace)
	if err != nil {
		return nil, Fail("WORKSPACE_KUBERNETES_UNAVAILABLE")
	}
	return &Kubernetes{
		Storage: KubernetesStorage{Config: config, StorageClass: p.Options.StorageClass, SizeGi: p.Options.SizeGi},
		Network: p.Options.Network, PreparationImage: p.Options.PreparationImage, Token: token,
		GitCredentials: p.GitCredentials, RegistryCredentials: p.RegistryCredentials,
	}, nil
}

func (p PlatformKubernetes) Provision(ctx context.Context, in Input, observe func(workspace.Runtime) error) (workspace.Runtime, error) {
	provider, err := p.provider()
	if err != nil {
		return in.Workspace.Runtime, err
	}
	defer clear(provider.Token)
	return provider.Provision(ctx, in, observe)
}

func (p PlatformKubernetes) ChangeLifecycle(ctx context.Context, in Input, action workspace.Action, observe func(workspace.Runtime) error) (workspace.Runtime, error) {
	provider, err := p.provider()
	if err != nil {
		return in.Workspace.Runtime, err
	}
	defer clear(provider.Token)
	return provider.ChangeLifecycle(ctx, in, action, observe)
}

func (p PlatformKubernetes) ReconcileHealth(ctx context.Context, store HealthStore) error {
	provider, err := p.provider()
	if err != nil {
		return err
	}
	defer clear(provider.Token)
	return provider.ReconcileHealth(ctx, store)
}
