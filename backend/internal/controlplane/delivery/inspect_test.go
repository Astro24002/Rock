package delivery

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/credential"
)

func TestInspectBoundResources(t *testing.T) {
	b := Binding{ID: uuid.New(), TeamID: uuid.New(), Namespace: "demo", ClusterUID: uuid.New(), NamespaceUID: uuid.New()}
	c := PlannedComponent{ID: uuid.New(), Name: "portal-api", Image: "registry.example/team/api@sha256:" + strings.Repeat("1", 64), Port: 8080}
	for _, test := range []struct {
		mode, action string
		fail         bool
	}{{"empty", "create", false}, {"match", "unchanged", false}, {"drift", "update", false}, {"other", "conflict", false}, {"forbidden", "", true}, {"proxy404", "", true}, {"recreated", "", true}} {
		t.Run(test.mode, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer test-token" {
					t.Error("unexpected request")
					w.WriteHeader(403)
					return
				}
				kind := "Deployment"
				switch r.URL.Path {
				case "/api/v1/namespaces/kube-system", "/api/v1/namespaces/demo":
					name := strings.TrimPrefix(r.URL.Path, "/api/v1/namespaces/")
					id := b.ClusterUID
					if name == "demo" {
						id = b.NamespaceUID
						if test.mode == "recreated" {
							id = uuid.New()
						}
					}
					fmt.Fprintf(w, `{"metadata":{"name":%q,"uid":%q},"status":{"phase":"Active"}}`, name, id)
					return
				case "/apis/apps/v1/namespaces/demo/deployments/portal-api":
				case "/api/v1/namespaces/demo/services/portal-api":
					kind = "Service"
				default:
					t.Error("unexpected URL", r.URL.Path)
					w.WriteHeader(403)
					return
				}
				switch test.mode {
				case "empty":
					w.WriteHeader(404)
					fmt.Fprint(w, `{"kind":"Status","reason":"NotFound","details":{"name":"portal-api"}}`)
					return
				case "proxy404":
					http.NotFound(w, r)
					return
				case "forbidden":
					w.WriteHeader(403)
					return
				}
				labels := map[string]string{"rock.dev/binding-id": b.ID.String(), "rock.dev/component-id": c.ID.String(), "rock.dev/team-id": b.TeamID.String()}
				if test.mode == "other" {
					delete(labels, "rock.dev/binding-id")
				}
				port := 8080
				if test.mode == "drift" {
					port = 9000
				}
				selector := map[string]string{"rock.dev/component-id": c.ID.String(), "rock.dev/binding-id": b.ID.String()}
				spec := map[string]any{"selector": selector, "type": "ClusterIP", "ports": []any{map[string]any{"port": port, "targetPort": port, "protocol": "TCP"}}}
				if kind == "Deployment" {
					container := map[string]any{"name": "app", "image": c.Image, "ports": []any{map[string]int{"containerPort": port}}, "resources": map[string]any{"limits": map[string]string{"cpu": "1", "memory": "1Gi"}}, "env": []any{map[string]string{"name": "KEY", "value": "sensitive-data"}}}
					spec = map[string]any{"replicas": 2, "selector": map[string]any{"matchLabels": selector}, "template": map[string]any{"spec": map[string]any{"containers": []any{container}}}}
				}
				json.NewEncoder(w).Encode(map[string]any{"kind": kind, "metadata": map[string]any{"uid": uuid.New(), "resourceVersion": "44", "name": c.Name, "namespace": "demo", "labels": labels}, "spec": spec})
			}))
			defer server.Close()
			cfg := credential.KubeConfig{Version: 1, Endpoint: server.URL, Namespace: b.Namespace, CAPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))}
			p := Plan{Binding: b, TargetVersion: 1, Components: []PlannedComponent{c}, Resources: Resources{Replicas: 2, CPUMilli: 1000, MemoryMi: 1024}}
			err := p.Inspect(context.Background(), cfg, []byte("test-token"))
			if test.fail {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			require.Len(t, p.Components[0].Changes, 2)
			for _, d := range p.Components[0].Changes {
				require.Equal(t, test.action, d.Action)
			}
			encoded, err := json.Marshal(p)
			require.NoError(t, err)
			require.NotContains(t, string(encoded), "sensitive-data")
			require.NotContains(t, string(encoded), "test-token")
		})
	}
}
