package workspaceruntime

import (
	"context"
	"encoding/base64"
	"encoding/json"

	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/devenvironment"
	"rock/internal/controlplane/environmentbuild"
	"rock/internal/controlplane/environmentcheck"
)

type RegistryCredential struct {
	Username, Endpoint string
	Secret             []byte `json:"-"`
}

type WorkspaceRegistryCredentialSource interface {
	LoadWorkspace(context.Context, Claim) (RegistryCredential, error)
}

type RegistryCredentialSource interface {
	WorkspaceRegistryCredentialSource
	LoadCheck(context.Context, environmentcheck.Claim) (RegistryCredential, error)
	LoadBuild(context.Context, environmentbuild.Claim) (RegistryCredential, error)
}

type RegistryPublishCredentialSource interface {
	LoadPublish(context.Context, environmentbuild.Claim) (RegistryCredential, error)
}

func (d *Docker) environmentImage(ctx context.Context, cfg devenvironment.Configuration, load func(context.Context) (RegistryCredential, error)) error {
	if cfg.RegistryCredentialID == nil {
		return d.image(ctx, cfg.ImageReference)
	}
	if d.RegistryCredentials == nil {
		return Fail("REGISTRY_CREDENTIAL_UNAVAILABLE")
	}
	auth, err := load(ctx)
	if err != nil {
		return err
	}
	authorization, err := registryAuthorization(auth, cfg.ImageReference)
	if err != nil {
		return err
	}
	// The Engine authenticates every private pull, including cached digests.
	return d.pullImage(ctx, cfg.ImageReference, authorization)
}

func registryAuthorization(auth RegistryCredential, image string) (string, error) {
	defer clear(auth.Secret)
	if !credential.MatchesRegistryImage(credential.Metadata{Kind: credential.Registry, Status: "active", Endpoint: auth.Endpoint}, image) {
		return "", Fail("REGISTRY_CREDENTIAL_UNAVAILABLE")
	}
	data, err := json.Marshal(struct {
		Username      string `json:"username"`
		Password      string `json:"password"`
		ServerAddress string `json:"serveraddress"`
	}{auth.Username, string(auth.Secret), auth.Endpoint})
	if err != nil {
		return "", Fail("REGISTRY_CREDENTIAL_UNAVAILABLE")
	}
	defer clear(data)
	return base64.URLEncoding.EncodeToString(data), nil
}
