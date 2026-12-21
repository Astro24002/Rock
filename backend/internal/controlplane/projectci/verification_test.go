package projectci

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/verification"
)

func TestVerifyDeploymentWorkflow(t *testing.T) {
	for _, scenario := range []string{"passed", "wrong-hash", "failed", "replacement", "changed-args", "wrong-output-path"} {
		t.Run(scenario, func(t *testing.T) {
			v := verification.Record{ID: uuid.NewString(), TeamID: uuid.NewString(), DeploymentID: uuid.NewString(), WorkflowName: "rock-joint-test", Namespace: "rock", Verifier: "registry.example/verify@sha256:" + strings.Repeat("a", 64), PolicyHash: strings.Repeat("b", 64), PlanHash: "sha256:" + strings.Repeat("c", 64)}
			v.Subject = `{"plan_hash":"` + v.PlanHash + `"}`
			if scenario == "replacement" {
				v.WorkflowUID = "old"
			}
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var wf map[string]any
				if r.Method == "GET" {
					if scenario != "replacement" {
						http.NotFound(w, r)
						return
					}
					wf = verificationWorkflow(v)
				} else {
					var body struct{ Workflow map[string]any }
					if json.NewDecoder(r.Body).Decode(&body) != nil {
						t.Error("invalid workflow")
						return
					}
					wf = body.Workflow
					template := wf["spec"].(map[string]any)["templates"].([]any)[0].(map[string]any)
					container := template["container"].(map[string]any)
					if container["command"].([]any)[0] != "/verify-deployment" || container["args"].([]any)[0] != v.Subject {
						t.Error("unexpected verification contract")
					}
					if scenario == "changed-args" {
						container["args"] = []string{"{}"}
					}
					if scenario == "wrong-output-path" {
						template["outputs"] = nil
					}
				}
				wf["metadata"].(map[string]any)["uid"] = "current"
				hash, phase := v.PlanHash, "Succeeded"
				if scenario == "wrong-hash" {
					hash = "other"
				}
				if scenario == "failed" {
					phase = "Failed"
				}
				wf["status"] = map[string]any{"phase": phase, "nodes": map[string]any{"verify": map[string]string{"type": "Pod", "phase": phase}}, "outputs": map[string]any{"parameters": []argoParameter{{Name: "verified-plan-hash", Value: hash}}}}
				json.NewEncoder(w).Encode(wf)
			}))
			defer server.Close()
			in := Input{Run: Run{Configuration: Config{ServerURL: server.URL, Namespace: "rock"}}, Token: []byte("test-token")}
			err := NewArgoClient(server.Client().Transport).Verify(context.Background(), in, &v)
			switch scenario {
			case "passed", "failed", "wrong-hash":
				require.NoError(t, err)
				if scenario == "wrong-hash" {
					require.Equal(t, "inconclusive", v.Status)
				} else {
					require.Equal(t, scenario, v.Status)
				}
			default:
				require.ErrorIs(t, err, ErrInvalid)
			}
		})
	}
}

func TestVerifyWorkflow(t *testing.T) {
	for _, test := range []struct{ phase, output, status string }{
		{"Succeeded", "match", "passed"}, {"Failed", "match", "failed"}, {"Succeeded", "wrong", "inconclusive"}, {"Succeeded", "missing", "inconclusive"}, {"Running", "missing", "running"}, {"Error", "missing", "inconclusive"},
	} {
		t.Run(test.phase+test.output, func(t *testing.T) {
			team, project := uuid.New(), uuid.New()
			policy := verification.Policy{TeamID: team, ProjectID: project, Verifier: "registry.example/check@sha256:" + strings.Repeat("f", 64), Version: 1, ValidHours: 2}
			v := verification.Record{ID: uuid.NewString(), TeamID: team.String(), ProjectID: project.String(), PolicyHash: policy.Hash(), Verifier: policy.Verifier, Namespace: "rock", WorkflowName: "rock-verify-test", Image: "registry.example/team/app@sha256:" + strings.Repeat("a", 64)}
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer test-token" {
					t.Error("missing token")
				}
				if r.Method == "GET" {
					http.NotFound(w, r)
					return
				}
				if r.URL.Path != "/api/v1/workflows/rock" {
					t.Error("wrong namespace")
				}
				var body struct{ Workflow map[string]any }
				if json.NewDecoder(r.Body).Decode(&body) != nil {
					t.Error("invalid workflow")
					return
				}
				wf := body.Workflow
				wf["metadata"].(map[string]any)["uid"] = "workflow-uid"
				status := map[string]any{"phase": test.phase, "nodes": map[string]any{"verify": map[string]any{"type": "Pod", "phase": test.phase}}}
				if test.output != "missing" {
					output := v.Image
					if test.output == "wrong" {
						output = "other"
					}
					status["outputs"] = map[string]any{"parameters": []argoParameter{{Name: "verified-image", Value: output}}}
				}
				wf["status"] = status
				json.NewEncoder(w).Encode(wf)
			}))
			defer server.Close()
			client := NewArgoClient(server.Client().Transport)
			in := Input{Run: Run{Configuration: Config{ServerURL: server.URL, Namespace: "rock"}}, Token: []byte("test-token")}
			require.NoError(t, client.Verify(context.Background(), in, &v))
			require.Equal(t, test.status, v.Status)
			now := time.Now()
			expiry := now.Add(time.Hour)
			v.FinishedAt = &now
			v.ExpiresAt = &expiry
			require.Equal(t, test.status == "passed", v.Blocker(policy, now) == "")
			require.NotEmpty(t, v.Blocker(policy, expiry))
			policy.Version++
			require.NotEmpty(t, v.Blocker(policy, now))
			require.ErrorIs(t, client.Verify(context.Background(), in, &v), ErrRemoteMissing)
			v.Image = "registry.example/team/app:latest"
			require.ErrorIs(t, client.Verify(context.Background(), in, &v), ErrInvalid)
		})
	}
}
