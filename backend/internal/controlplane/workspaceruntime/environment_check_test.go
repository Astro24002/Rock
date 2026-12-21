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
	"rock/internal/controlplane/environmentcheck"
)

func TestEnvironmentCleanupNeverDeletesForeignContainersOrVolumes(t *testing.T) {
	for _, kind := range []string{"container", "volume"} {
		t.Run(kind, func(t *testing.T) {
			id := uuid.New()
			image := "example.com/ide@sha256:" + strings.Repeat("a", 64)
			mutations := 0
			server := httptest.NewServer(http.HandlerFunc(func(res http.ResponseWriter, req *http.Request) {
				if req.Method != "GET" {
					mutations++
					res.WriteHeader(500)
					return
				}
				path := strings.TrimPrefix(req.URL.Path, "/v1.45")
				switch {
				case path == "/containers/json":
					if kind == "container" {
						_, _ = res.Write([]byte(`[{"Id":"foreign"}]`))
					} else {
						_, _ = res.Write([]byte(`[]`))
					}
				case path == "/containers/foreign/json":
					_ = json.NewEncoder(res).Encode(map[string]any{"Id": "foreign", "Config": map[string]any{"Image": image, "Labels": map[string]string{namespaceLabel: "foreign", workspaceLabel: id.String(), "rock.controlplane.role": "environment-check"}}})
				case strings.HasPrefix(path, "/volumes/"):
					_ = json.NewEncoder(res).Encode(map[string]any{"Labels": map[string]string{namespaceLabel: "foreign", workspaceLabel: id.String(), "rock.controlplane.role": "environment-check"}})
				default:
					t.Errorf("unexpected request %s", path)
					res.WriteHeader(500)
				}
			}))
			defer server.Close()
			client := server.Client()
			client.Transport = rewriteDockerTransport{base: server.URL, inner: http.DefaultTransport}
			d := &Docker{namespace: "test", client: client}
			err := d.CleanupEnvironment(context.Background(), environmentcheck.Input{Check: environmentcheck.Check{ID: id, ImageReference: image}})
			require.Error(t, err)
			require.Zero(t, mutations)
		})
	}
}
