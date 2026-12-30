package projectci

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Exercise real Argo cancellation without a build Pod, registry, or business data.
func TestDevCancelWorkflow(t *testing.T) {
	if os.Getenv("ROCK_CI_DRILL") != "cancel-rock-dev" {
		t.Skip("explicit local K3s acceptance only")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	host, err := exec.CommandContext(ctx, "kubectl", "config", "view", "--minify", "-o", "jsonpath={.clusters[0].cluster.server}").Output()
	require.NoError(t, err)
	require.Contains(t, []string{"https://127.0.0.1:6443", "https://localhost:6443"}, string(host))

	r := recoveryRun()
	r.Configuration.Namespace = "rock-dev"
	wf := buildWorkflow(r, 1)
	spec := wf["spec"].(object)
	wf["spec"] = object{
		"arguments": spec["arguments"], "entrypoint": "hold",
		"serviceAccountName": "rock-workflow-executor", "automountServiceAccountToken": false,
		"executor":              object{"serviceAccountName": "rock-workflow-executor"},
		"templates":             []object{{"name": "hold", "suspend": object{}}},
		"activeDeadlineSeconds": 120, "ttlStrategy": object{"secondsAfterCompletion": 60},
	}
	raw, err := json.Marshal(wf)
	require.NoError(t, err)
	create := exec.CommandContext(ctx, "kubectl", "-n", "rock-dev", "create", "-f", "-", "-o", "jsonpath={.metadata.uid}")
	create.Stdin = bytes.NewReader(raw)
	uid, err := create.Output()
	require.NoError(t, err)
	require.NotEmpty(t, uid)
	defer func() {
		cleanup, done := context.WithTimeout(context.Background(), 20*time.Second)
		defer done()
		require.NoError(t, exec.CommandContext(cleanup, "kubectl", "-n", "rock-dev", "delete", "workflows.argoproj.io", "--selector=rock.dev/run-id="+r.ID.String(), "--ignore-not-found").Run())
	}()

	socket := filepath.Join(t.TempDir(), "api")
	proxy := exec.CommandContext(ctx, "kubectl", "proxy", "--unix-socket="+socket,
		"--accept-paths=^/apis/argoproj[.]io/v1alpha1/namespaces/rock-dev/workflows/"+r.WorkflowName+"$",
		"--reject-methods=^(POST|PUT|DELETE)$")
	require.NoError(t, proxy.Start())
	defer func() { cancel(); _ = proxy.Wait() }()
	require.Eventually(t, func() bool { _, err := os.Stat(socket); return err == nil }, 5*time.Second, 50*time.Millisecond)
	tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}}
	defer tr.CloseIdleConnections()
	k := kubeAPI{client: &http.Client{Transport: tr, Timeout: 5 * time.Second}, endpoint: "http://localhost"}
	// Simulate a lost submit response: first poll must adopt the existing UID.
	r.CancelRequested = true
	for ctx.Err() == nil {
		result, e := (Native{}).reconcileWorkflow(ctx, Input{Run: r}, k)
		if e == nil {
			require.Equal(t, strings.TrimSpace(string(uid)), result.WorkflowUID)
			r.Result = result
			if r.Terminal() {
				require.Equal(t, "canceled", r.Status)
				require.NotNil(t, r.FinishedAt)
				t.Log("Argo observed the original UID and confirmed cancellation")
				return
			}
		} else if e != ErrRemote {
			t.Fatal(e)
		}
		time.Sleep(time.Second)
	}
	t.Fatal("cancellation was not confirmed")
}
