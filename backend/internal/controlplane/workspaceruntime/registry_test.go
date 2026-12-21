package workspaceruntime

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/devenvironment"
	"rock/internal/controlplane/environmentbuild"
	"rock/internal/controlplane/environmentcheck"
)

type testRegistrySource struct{}

func (testRegistrySource) LoadWorkspace(context.Context, Claim) (RegistryCredential, error) {
	return RegistryCredential{}, nil
}
func (testRegistrySource) LoadCheck(context.Context, environmentcheck.Claim) (RegistryCredential, error) {
	return RegistryCredential{}, nil
}
func (testRegistrySource) LoadBuild(context.Context, environmentbuild.Claim) (RegistryCredential, error) {
	return RegistryCredential{}, nil
}

func TestPrivateImageUsesOnlyEngineAuthHeaderAndDoesNotTrustCache(t *testing.T) {
	secret := []byte("registry-header-canary")
	image := "registry.example.com/team/ide@sha256:" + strings.Repeat("a", 64)
	var headers []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "POST", r.Method)
		require.Equal(t, "/v1.45/images/create", r.URL.Path)
		require.Equal(t, image, r.URL.Query().Get("fromImage"))
		require.NotContains(t, r.URL.String(), "canary")
		headers = append(headers, r.Header.Get("X-Registry-Auth"))
		fmt.Fprint(w, `{"error":"remote response registry-header-canary"}`)
	}))
	defer server.Close()
	client := server.Client()
	client.Transport = rewriteDockerTransport{base: server.URL, inner: http.DefaultTransport}
	d := &Docker{client: client, RegistryCredentials: testRegistrySource{}}
	id := uuid.New()
	err := d.environmentImage(context.Background(), devenvironment.Configuration{ImageReference: image, RegistryCredentialID: &id}, func(context.Context) (RegistryCredential, error) {
		return RegistryCredential{Endpoint: "https://registry.example.com", Username: "user", Secret: secret}, nil
	})
	require.EqualError(t, err, "WORKSPACE_IMAGE_PULL_FAILED")
	require.Equal(t, make([]byte, len(secret)), secret)
	require.Len(t, headers, 1)
	data, err := base64.URLEncoding.DecodeString(headers[0])
	require.NoError(t, err)
	var auth map[string]string
	require.NoError(t, json.Unmarshal(data, &auth))
	require.Equal(t, map[string]string{"username": "user", "password": "registry-header-canary", "serveraddress": "https://registry.example.com"}, auth)
}

func TestAnonymousQualifiedAndHubAliasImagesCannotReusePrivateCache(t *testing.T) {
	for _, image := range []string{"registry.example.com/team/ide", "ide"} {
		t.Run(image, func(t *testing.T) {
			pulls := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == "GET" {
					fmt.Fprint(w, `{"RepoDigests":["docker.io/library/ide@sha256:`+strings.Repeat("a", 64)+`"]}`)
					return
				}
				pulls++
				require.Equal(t, "e30=", r.Header.Get("X-Registry-Auth"))
				w.WriteHeader(401)
			}))
			defer server.Close()
			client := server.Client()
			client.Transport = rewriteDockerTransport{base: server.URL, inner: http.DefaultTransport}
			d := &Docker{client: client}
			require.EqualError(t, d.image(context.Background(), image+"@sha256:"+strings.Repeat("a", 64)), "WORKSPACE_IMAGE_PULL_FAILED")
			require.Equal(t, 1, pulls)
		})
	}
}
