package workspaceruntime

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/devenvironment"
	"rock/internal/controlplane/environmentbuild"
)

func TestEnvironmentBuildReusesOwnedCandidateAndReadsStructuredPublishedDigest(t *testing.T) {
	id, envID := uuid.New(), uuid.New()
	repo := "localhost:15000/rock/test/" + envID.String()
	expected := repo + "@sha256:" + strings.Repeat("b", 64)
	pushed := false
	imageReads := 0
	server := httptest.NewServer(http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
		path := strings.TrimPrefix(req.URL.Path, "/v1.45")
		switch {
		case req.Method == "GET" && (strings.HasPrefix(path, "/containers/") || strings.HasPrefix(path, "/networks/")):
			res.WriteHeader(404)
		case req.Method == "GET" && strings.HasPrefix(path, "/images/"):
			imageReads++
			_ = json.NewEncoder(res).Encode(map[string]any{"Config": map[string]any{"Labels": map[string]string{namespaceLabel: "test", buildLabel: id.String()}}, "RepoDigests": []string{expected}})
		case req.Method == "POST" && strings.HasSuffix(path, "/push"):
			require.Equal(t, "e30=", req.Header.Get("X-Registry-Auth"))
			require.Equal(t, "build-"+id.String(), req.URL.Query().Get("tag"))
			pushed = true
			_, _ = res.Write([]byte("{\"status\":\"pushed\"}\n"))
		default:
			t.Errorf("unexpected mutation or request: %s %s", req.Method, path)
			res.WriteHeader(500)
		}
	}))
	defer server.Close()
	client := server.Client()
	client.Transport = rewriteDockerTransport{base: server.URL, inner: http.DefaultTransport}
	d := &Docker{client: client, namespace: "test", RegistryPrefix: "localhost:15000/rock"}
	config := devenvironment.Configuration{ImageReference: "example.com/ide@sha256:" + strings.Repeat("a", 64)}
	require.NoError(t, config.Normalize())
	in := environmentbuild.Input{Build: environmentbuild.Build{ID: id, EnvironmentID: envID, Script: "true"}, Source: devenvironment.Version{ID: uuid.New(), EnvironmentID: uuid.New(), Name: "base", Configuration: config, CreatedByUserID: uuid.New(), CreatedAt: time.Now().UTC()}}
	image, err := d.BuildEnvironment(context.Background(), in, func(string) error { return nil })
	require.NoError(t, err)
	require.Equal(t, expected, image)
	require.True(t, pushed)
	require.Equal(t, 2, imageReads)
}

func TestEnvironmentBuildCleanupRefusesForeignResources(t *testing.T) {
	for _, kind := range []string{"container", "network"} {
		t.Run(kind, func(t *testing.T) {
			mutations := 0
			server := httptest.NewServer(http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
				if req.Method != "GET" {
					mutations++
					res.WriteHeader(500)
					return
				}
				if strings.Contains(req.URL.Path, "/containers/") {
					if kind == "container" {
						_, _ = res.Write([]byte(`{"Id":"foreign","Config":{"Labels":{"rock.controlplane.namespace":"other"}}}`))
					} else {
						res.WriteHeader(404)
					}
					return
				}
				_, _ = res.Write([]byte(`{"Id":"foreign","Labels":{"rock.controlplane.namespace":"other"}}`))
			}))
			defer server.Close()
			client := server.Client()
			client.Transport = rewriteDockerTransport{base: server.URL, inner: http.DefaultTransport}
			d := &Docker{client: client, namespace: "test"}
			require.Error(t, d.CleanupBuild(context.Background(), environmentbuild.Input{Build: environmentbuild.Build{ID: uuid.New()}}))
			require.Zero(t, mutations)
		})
	}
}

type publishRegistrySource struct {
	testRegistrySource
	auth  RegistryCredential
	err   error
	claim environmentbuild.Claim
}

func (s *publishRegistrySource) LoadPublish(_ context.Context, c environmentbuild.Claim) (RegistryCredential, error) {
	s.claim = c
	return s.auth, s.err
}

func TestPrivatePublicationAuthenticatesCachedCandidateAndClearsSecrets(t *testing.T) {
	for _, scenario := range []string{"success", "rejected", "unavailable", "wrong-origin", "changed-target"} {
		t.Run(scenario, func(t *testing.T) {
			id, envID, credentialID := uuid.New(), uuid.New(), uuid.New()
			repo := "registry.example.com/rock/test/" + envID.String()
			expected := repo + "@sha256:" + strings.Repeat("b", 64)
			secret := []byte("publish-header-canary")
			source := &publishRegistrySource{auth: RegistryCredential{Endpoint: "https://registry.example.com", Username: "publisher", Secret: secret}}
			if scenario == "unavailable" {
				source.err = Fail("REGISTRY_CREDENTIAL_UNAVAILABLE")
			}
			if scenario == "wrong-origin" {
				source.auth.Endpoint = "https://other.example.com"
			}
			pushes := 0
			server := httptest.NewServer(http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
				path := strings.TrimPrefix(req.URL.Path, "/v1.45")
				if req.Method == "POST" && strings.HasSuffix(path, "/push") {
					pushes++
					data, err := base64.URLEncoding.DecodeString(req.Header.Get("X-Registry-Auth"))
					require.NoError(t, err)
					var auth map[string]string
					require.NoError(t, json.Unmarshal(data, &auth))
					require.Equal(t, map[string]string{"username": "publisher", "password": "publish-header-canary", "serveraddress": "https://registry.example.com"}, auth)
					require.NotContains(t, req.URL.String(), "canary")
					if scenario == "rejected" {
						_, _ = res.Write([]byte(`{"error":"publish-header-canary"}`))
						return
					}
					_ = json.NewEncoder(res).Encode(map[string]any{"aux": map[string]string{"Digest": "sha256:" + strings.Repeat("b", 64)}})
					return
				}
				require.Empty(t, req.Header.Get("X-Registry-Auth"))
				if req.Method == "GET" && strings.HasPrefix(path, "/images/") {
					_ = json.NewEncoder(res).Encode(map[string]any{"Config": map[string]any{"Labels": map[string]string{namespaceLabel: "test", buildLabel: id.String()}}})
					return
				}
				res.WriteHeader(404)
			}))
			defer server.Close()
			client := server.Client()
			client.Transport = rewriteDockerTransport{base: server.URL, inner: http.DefaultTransport}
			d := &Docker{client: client, namespace: "test", RegistryPrefix: "registry.example.com/rock", RegistryCredentials: source}
			cfg := devenvironment.Configuration{ImageReference: "local-ide@sha256:" + strings.Repeat("a", 64)}
			require.NoError(t, cfg.Normalize())
			in := environmentbuild.Input{Claim: environmentbuild.Claim{BuildID: id, Token: uuid.New(), MessageID: uuid.New()}, Build: environmentbuild.Build{ID: id, EnvironmentID: envID, RegistryPrefix: d.RegistryPrefix, PublishCredentialID: &credentialID, Script: "true"}, Source: devenvironment.Version{ID: uuid.New(), EnvironmentID: uuid.New(), Name: "base", Configuration: cfg, CreatedByUserID: uuid.New(), CreatedAt: time.Now().UTC()}}
			if scenario == "changed-target" {
				in.Build.RegistryPrefix = "changed.example.com/rock"
			}
			image, err := d.BuildEnvironment(context.Background(), in, func(string) error { return nil })
			switch scenario {
			case "success":
				require.NoError(t, err)
				require.Equal(t, expected, image)
			case "rejected":
				require.EqualError(t, err, "ENVIRONMENT_BUILD_PUBLISH_FAILED")
			case "changed-target":
				require.EqualError(t, err, "ENVIRONMENT_BUILD_REGISTRY_CHANGED")
			default:
				require.EqualError(t, err, "REGISTRY_CREDENTIAL_UNAVAILABLE")
			}
			if scenario == "success" || scenario == "rejected" {
				require.Equal(t, 1, pushes)
			} else {
				require.Zero(t, pushes)
			}
			if scenario != "changed-target" {
				require.Equal(t, in.Claim, source.claim)
			}
			if scenario == "success" || scenario == "rejected" || scenario == "wrong-origin" {
				require.Equal(t, make([]byte, len(secret)), secret)
			}
		})
	}
}
