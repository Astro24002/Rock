package workspaceruntime

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/devenvironment"
	"rock/internal/controlplane/workspace"
)

func TestHealthInspectionChecksFixedInstanceAndNeverRepairsResources(t *testing.T) {
	for _, kind := range []string{"healthy", "ide", "ssh", "both", "probe", "stopped", "missing", "unreachable", "foreign", "replaced", "image", "mount"} {
		t.Run(kind, func(t *testing.T) {
			w := workspace.Workspace{ID: uuid.New(), Name: "rock-health-test", ImageReference: "example.com/ide@sha256:" + strings.Repeat("a", 64), Runtime: workspace.Runtime{Backend: "docker", InstanceID: "original", IDEReady: true, SSHReady: true}}
			d := &Docker{namespace: "test"}
			labels, image, instance, volume := d.labels(w), w.ImageReference, "original", "rock-ws-"+w.ID.String()
			switch kind {
			case "foreign":
				labels[namespaceLabel] = "other"
			case "replaced":
				instance = "replacement"
			case "image":
				image = "different"
			case "mount":
				volume = "other-volume"
			}
			execs := 0
			server := httptest.NewServer(http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
				path := strings.TrimPrefix(req.URL.Path, "/v1.45")
				if path == "/containers/"+w.Name+"/json" && req.Method == "GET" {
					if kind == "missing" {
						res.WriteHeader(404)
						return
					}
					if kind == "unreachable" {
						res.WriteHeader(500)
						return
					}
					_ = json.NewEncoder(res).Encode(map[string]any{"Id": instance, "Config": map[string]any{"Image": image, "Labels": labels}, "State": map[string]bool{"Running": kind != "stopped"}, "Mounts": []map[string]string{{"Type": "volume", "Name": volume, "Destination": "/workspace"}}})
					return
				}
				switch path {
				case "/containers/original/exec":
					require.Equal(t, "POST", req.Method)
					execs++
					_, _ = res.Write([]byte(`{"Id":"probe"}`))
				case "/exec/probe/start":
					res.WriteHeader(200)
				case "/exec/probe/json":
					code := map[string]int{"healthy": 0, "ide": 1, "ssh": 2, "both": 3, "probe": 127}[kind]
					_ = json.NewEncoder(res).Encode(map[string]any{"Running": false, "ExitCode": code})
				default:
					t.Errorf("health check attempted unexpected operation %s %s", req.Method, path)
					res.WriteHeader(500)
				}
			}))
			defer server.Close()
			d.client = server.Client()
			d.client.Transport = rewriteDockerTransport{base: server.URL, inner: http.DefaultTransport}
			value := d.CheckHealth(context.Background(), Input{Workspace: w, Configuration: devenvironment.Configuration{ImageReference: w.ImageReference}})
			require.NotNil(t, value.Health.CheckedAt)
			require.Equal(t, kind == "healthy" || kind == "ssh", value.IDEReady)
			require.Equal(t, kind == "healthy" || kind == "ide", value.SSHReady)
			switch kind {
			case "healthy":
				require.Equal(t, "healthy", value.Health.Status)
				require.Empty(t, value.Health.ErrorCode)
			case "ide", "ssh", "both", "stopped", "missing":
				require.Equal(t, "degraded", value.Health.Status)
			default:
				require.Equal(t, "unknown", value.Health.Status)
			}
			if kind == "foreign" || kind == "replaced" || kind == "image" || kind == "mount" {
				require.Equal(t, "WORKSPACE_RESOURCE_CONFLICT", value.Health.ErrorCode)
			}
			if kind != "healthy" && kind != "ide" && kind != "ssh" && kind != "both" && kind != "probe" {
				require.Zero(t, execs)
			}
		})
	}
}

type rewriteDockerTransport struct {
	base  string
	inner http.RoundTripper
}

func (t rewriteDockerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	copy := req.Clone(req.Context())
	copy.URL.Scheme = "http"
	copy.URL.Host = strings.TrimPrefix(t.base, "http://")
	return t.inner.RoundTrip(copy)
}
