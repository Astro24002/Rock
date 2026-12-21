package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/persistence"
	"rock/internal/controlplane/testkit"
	"rock/internal/controlplane/verification"
)

// Serve the embedded console and real HTTP handlers without starting a second
// controller: the parent drill owns the lease and checks each Kubernetes write.
func TestK3sDeliveryWeb(t *testing.T) {
	if os.Getenv("ROCK_K3S_WEB_INPUT") == "" {
		t.Skip("run bash dev/k3s/drill-delivery.sh --web")
	}
	db, vault := testkit.DrillDB(t)
	repo := persistence.NewRepository(db)
	var input struct {
		Phase    string                `json:"phase"`
		Team     string                `json:"team"`
		Binding  string                `json:"binding"`
		Password string                `json:"password"`
		Policies verification.Policies `json:"policies,omitempty"`
		URL      string                `json:"url"`
	}
	require.NoError(t, json.Unmarshal([]byte(os.Getenv("ROCK_K3S_WEB_INPUT")), &input))
	repo.VerificationPolicies, input.Policies = input.Policies, nil
	gin.SetMode(gin.TestMode)
	server := httptest.NewUnstartedServer(nil)
	input.URL = "http://" + server.Listener.Addr().String()
	t.Setenv("ROCK_CONTROL_PLANE_PUBLIC_ORIGIN", input.URL)
	t.Setenv("ROCK_DIRECT_DEPLOYMENTS", "true")
	t.Setenv("ROCK_RUNTIME_LOGS", "true")
	server.Config.Handler = buildRouterWithVault(repo, nil, systemClock{}, vault)
	server.Start()
	defer server.Close()
	data, err := json.Marshal(input)
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "node", "../../../dev/controlplane/check-delivery-live.cjs")
	for _, key := range []string{"PATH", "HOME", "ROCK_PLAYWRIGHT_MODULE", "PLAYWRIGHT_BROWSERS_PATH"} {
		if value, ok := os.LookupEnv(key); ok {
			cmd.Env = append(cmd.Env, key+"="+value)
		}
	}
	cmd.Stdin = bytes.NewReader(data)
	out, err := cmd.CombinedOutput()
	require.NoErrorf(t, err, "Playwright: %s", out)
}
