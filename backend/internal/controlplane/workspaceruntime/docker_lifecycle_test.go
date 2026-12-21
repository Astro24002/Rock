package workspaceruntime

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/workspace"
)

func TestDockerRejectsOtherRuntimeBeforeObservation(t *testing.T) {
	provider := &Docker{namespace: "test"}
	for _, runtime := range []workspace.Runtime{
		{Backend: "kubernetes", Namespace: "test", VolumeUID: "claim-uid"},
		{Backend: "docker", Namespace: "foreign"},
		{Backend: "docker", GatewayNamespace: "foreign"},
	} {
		input := Input{Workspace: workspace.Workspace{Runtime: runtime}}
		observe := func(workspace.Runtime) error { t.Fatal("foreign runtime observed"); return nil }
		value, err := provider.Provision(context.Background(), input, observe)
		require.EqualError(t, err, "WORKSPACE_RESOURCE_CONFLICT")
		require.Equal(t, runtime, value)
		value, err = provider.SyncSSH(context.Background(), input, nil)
		require.EqualError(t, err, "WORKSPACE_RESOURCE_CONFLICT")
		require.Equal(t, runtime, value)
		for _, action := range []workspace.Action{workspace.ActionPause, workspace.ActionResume, workspace.ActionRecycle} {
			value, err = provider.ChangeLifecycle(context.Background(), input, action, observe)
			require.EqualError(t, err, "WORKSPACE_RESOURCE_CONFLICT")
			require.Equal(t, runtime, value)
		}
	}
}

func TestDockerLifecycleRejectsForeignOrReplacedResourcesBeforeMutation(t *testing.T) {
	for _, kind := range []string{"namespace", "instance", "image", "mount", "missing"} {
		for _, action := range []workspace.Action{workspace.ActionPause, workspace.ActionResume, workspace.ActionRecycle} {
			if kind == "missing" && action == workspace.ActionRecycle {
				continue
			}
			t.Run(kind+"/"+string(action), func(t *testing.T) {
				w := workspace.Workspace{ID: uuid.New(), Name: "rock-lifecycle-test", ImageReference: "example.com/ide@sha256:" + strings.Repeat("b", 64), Runtime: workspace.Runtime{Backend: "docker", InstanceID: "original"}}
				labels := map[string]string{namespaceLabel: "test", workspaceLabel: w.ID.String()}
				image, instance, volume := w.ImageReference, "original", "rock-ws-"+w.ID.String()
				switch kind {
				case "namespace":
					labels[namespaceLabel] = "foreign"
				case "instance":
					instance = "replacement"
				case "image":
					image = "other-image"
				case "mount":
					volume = "foreign-volume"
				}
				mutations := 0
				server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, r *http.Request) {
					if r.Method != "GET" {
						mutations++
						response.WriteHeader(500)
						return
					}
					if kind == "missing" {
						response.WriteHeader(404)
						return
					}
					_ = json.NewEncoder(response).Encode(map[string]any{"Id": instance, "Config": map[string]any{"Image": image, "Labels": labels}, "State": map[string]any{"Running": true}, "Mounts": []map[string]string{{"Type": "volume", "Name": volume, "Destination": "/workspace"}}})
				}))
				defer server.Close()
				transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
					return (&net.Dialer{}).DialContext(ctx, "tcp", server.Listener.Addr().String())
				}}
				defer transport.CloseIdleConnections()
				provider := &Docker{namespace: "test", client: &http.Client{Transport: transport}}
				_, err := provider.ChangeLifecycle(context.Background(), Input{Workspace: w}, action, func(workspace.Runtime) error { return nil })
				var failure *Failure
				require.ErrorAs(t, err, &failure)
				code := "WORKSPACE_RESOURCE_CONFLICT"
				if kind == "missing" {
					code = "WORKSPACE_INSTANCE_MISSING"
				}
				require.Equal(t, code, failure.Code)
				require.Zero(t, mutations, "unowned resources must never be stopped, started or removed")
			})
		}
	}
}
