package workspaceaccess

import (
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestWorkspaceOriginsAreIsolated(t *testing.T) {
	c := Config{URLTemplate: "https://{workspace_id}.ide.example.net", ControlOrigin: "https://rock.example.com", Namespace: "test"}
	require.NoError(t, c.Validate())
	id := uuid.New()
	got, ok := c.WorkspaceHost(id.String() + ".ide.example.net")
	require.True(t, ok)
	require.Equal(t, id, got)
	for _, host := range []string{id.String() + ".ide.example.net.evil.com", id.String() + ".ide.example.net:444", "rock.example.com"} {
		_, ok := c.WorkspaceHost(host)
		require.False(t, ok)
	}
	for _, template := range []string{"https://ide.example.net/{workspace_id}", "http://{workspace_id}.ide.example.net", "https://{workspace_id}.example.com", "https://{workspace_id}.ide.example.net/?x=1"} {
		invalid := c
		invalid.URLTemplate = template
		require.Error(t, invalid.Validate(), template)
	}
	local := Config{URLTemplate: "http://{workspace_id}.localhost:8093", ControlOrigin: "http://127.0.0.1:8090", Namespace: "test"}
	require.NoError(t, local.Validate())
}

func TestPublicOriginDoesNotEnableWorkspaceGateway(t *testing.T) {
	for _, key := range []string{"ROCK_WORKSPACE_URL_TEMPLATE", "ROCK_WORKSPACE_NAMESPACE", "ROCK_WORKSPACE_SSH_PUBLIC_ADDRESS", "ROCK_WORKSPACE_SSH_HOST_PUBLIC_KEY_FILE", "ROCK_WORKSPACE_KUBERNETES_CONFIG_FILE"} {
		t.Setenv(key, "")
	}
	t.Setenv("ROCK_CONTROL_PLANE_PUBLIC_ORIGIN", "https://rock.example.com")
	c, err := LoadConfig()
	require.NoError(t, err)
	require.False(t, c.Enabled())
}
