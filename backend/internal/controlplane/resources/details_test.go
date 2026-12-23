package resources

import (
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWorkloadDetailsReadOnlySelectedFields(t *testing.T) {
	r := testReader(t, func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == nsPath {
			io.WriteString(w, activeNS)
			return
		}
		assert.Equal(t, diagnosticPath, req.URL.Path)
		io.WriteString(w, `{"metadata":{"namespace":"dev","name":"api.v2","uid":"`+podUID+`","labels":{"app":"api","token":"private-label"},"annotations":{"app":"private-annotation"}},
		"spec":{"serviceAccountName":"private-account","restartPolicy":"Always","terminationGracePeriodSeconds":0,
		"containers":[{"name":"api","args":["private-arg"],"ports":[{"containerPort":8080,"protocol":"TCP"}],
		"env":[{"name":"TOKEN","value":"private-value"}],"resources":{"requests":{"cpu":"25m"},"limits":{"memory":"128Mi"}},
		"livenessProbe":{"exec":{"command":["private-command"]}},"readinessProbe":{"periodSeconds":5,"httpGet":{"path":"private-path","httpHeaders":[{"name":"Authorization","value":"private-key"}]}}}],
		"initContainers":[{"name":"setup"}]},"status":{"hostIP":"10.0.0.5","qosClass":"Burstable",
		"conditions":[{"type":"Ready","reason":"ContainersNotReady","status":"False","message":"private-error"},{"type":"private-type","status":"True"}],
		"initContainerStatuses":[{"name":"setup","state":{"terminated":{"exitCode":0}}}],
		"containerStatuses":[{"name":"api","lastState":{"terminated":{"exitCode":137,"message":"private-message"}}}]}}`)
	})
	result, err := runDiagnostic(t, r, "details", "")
	require.NoError(t, err)
	raw, err := json.Marshal(result)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "private")
	d := result.Details
	require.NotNil(t, d)
	require.Equal(t, "api", d.Labels["app"])
	require.Equal(t, "Burstable", d.QOS)
	require.Zero(t, *d.Grace)
	require.Len(t, d.Conditions, 1)
	require.Len(t, d.Containers, 2)
	c := d.Containers[0]
	require.Equal(t, "25m", c.Requests.CPU)
	require.Equal(t, "128Mi", c.Limits.Memory)
	require.Equal(t, 8080, c.Ports[0].Port)
	require.Equal(t, "HTTP", c.Probes[0].Method)
	require.Equal(t, 5, c.Probes[0].Period)
	require.Equal(t, "Exec", c.Probes[1].Method)
	require.Equal(t, 137, c.Previous.ExitCode)
	require.Zero(t, d.Containers[1].Terminated.ExitCode)
	_, err = r.Diagnose(t.Context(), testTeam, "dev", "pods", "api.v2", uuid.New(), "details", LogOptions{})
	require.ErrorIs(t, err, ErrChanged)
	_, err = r.Diagnose(t.Context(), testTeam, "dev", "secrets", "api.v2", uuid.MustParse(podUID), "details", LogOptions{})
	require.ErrorIs(t, err, ErrKind)
}

func TestDeploymentDetails(t *testing.T) {
	var source detailSource
	require.NoError(t, json.Unmarshal([]byte(`{"metadata":{"generation":4},"spec":{"strategy":{"type":"RollingUpdate","rollingUpdate":{"maxSurge":"25%","maxUnavailable":0}},"template":{"spec":{"containers":[{"name":"api"}]}}},"status":{"observedGeneration":3,"replicas":2}}`), &source))
	d := source.details("deployments")
	require.Equal(t, "25%", d.MaxSurge)
	require.Equal(t, "0", d.MaxUnavailable)
	require.Equal(t, 2, *d.Replicas)
	require.Zero(t, *d.Unavailable)
	require.Equal(t, int64(3), d.ObservedGeneration)
	require.Equal(t, "api", d.Containers[0].Name)
}
