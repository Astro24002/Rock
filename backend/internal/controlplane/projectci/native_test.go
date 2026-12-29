package projectci

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// Local acceptance only: the operator supplies the stored result and a
// loopback kubectl proxy restricted to the development workflow Pods.
func TestDevRunLogs(t *testing.T) {
	if os.Getenv("ROCK_CI_DRILL") != "logs-rock-dev" {
		t.Skip("explicit development acceptance only")
	}
	var run Run
	require.NoError(t, json.Unmarshal([]byte(os.Getenv("DRILL_CI_LOG_INPUT")), &run))
	require.NotEmpty(t, run.WorkflowUID)
	require.NotEqual(t, uuid.Nil, run.ID)
	require.Equal(t, WorkflowName(run.ID), run.WorkflowName)
	run.Configuration.Namespace = "rock-dev"
	k := kubeAPI{client: &http.Client{Timeout: 10 * time.Second}, endpoint: "http://127.0.0.1:18823"}
	steps := []string{"build", "publish"}
	if run.Configuration.Dockerfile != nil && run.Configuration.Dockerfile.PipelineTemplate == ContainerPipeline {
		steps = []string{"prepare", "check", "build", "publish"}
	}
	for _, step := range steps {
		text, err := k.readRunLogs(t.Context(), run, LogOptions{Step: step, Tail: 200})
		require.NoError(t, err)
		require.True(t, len(text) > 0 && !strings.Contains(text, "已清理") && !strings.Contains(text, "没有日志输出"))
		t.Logf("%s %s bytes=%d", run.ID, step, len(text))
	}
}

func TestNativeRunLogSelection(t *testing.T) {
	r := Run{WorkflowName: "rock-ci-test", Configuration: Config{Namespace: "rock-dev"}}
	r.WorkflowUID = "workflow-uid"
	r.Status = "succeeded"
	r.Steps = []Step{{ID: "a", Name: "build", Type: "Pod"}, {ID: "b", Name: "publish", Type: "Pod"}}
	for _, tc := range []struct {
		name, owner, after string
		changed            bool
	}{
		{"matching", "workflow-uid", "pod-uid", false},
		{"other workflow", "other", "pod-uid", false},
		{"replaced pod", "workflow-uid", "different", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				switch req.URL.Path {
				case "/api/v1/namespaces/rock-dev/pods":
					fmt.Fprintf(w, `{"items":[{"metadata":{"name":"build-pod","uid":"a-uid","annotations":{"workflows.argoproj.io/node-id":"a"},"ownerReferences":[{"kind":"Workflow","uid":"workflow-uid","name":"rock-ci-test","controller":true}]}},{"metadata":{"name":"publish-pod","uid":"pod-uid","annotations":{"workflows.argoproj.io/node-id":"b"},"ownerReferences":[{"kind":"Workflow","uid":"%s","name":"rock-ci-test","controller":true}]}}]}`, tc.owner)
				case "/api/v1/namespaces/rock-dev/pods/publish-pod/log":
					if req.URL.Query().Get("container") != "main" || req.URL.Query().Get("tailLines") != "500" || tc.owner != r.WorkflowUID {
						t.Error("unexpected log request")
					}
					fmt.Fprint(w, "\x1b[32mpushed\x1b[0m")
				case "/api/v1/namespaces/rock-dev/pods/publish-pod":
					fmt.Fprintf(w, `{"metadata":{"uid":"%s"}}`, tc.after)
				default:
					t.Error("unselected pod accessed")
					w.WriteHeader(403)
				}
			}))
			defer server.Close()
			k := kubeAPI{client: server.Client(), endpoint: server.URL}
			content, err := k.readRunLogs(t.Context(), r, LogOptions{Step: "publish", Tail: 500})
			if tc.changed {
				require.ErrorIs(t, err, ErrRemote)
				require.Empty(t, content)
				return
			}
			require.NoError(t, err)
			if tc.owner == r.WorkflowUID {
				require.Equal(t, "pushed\n", content)
			} else {
				require.Contains(t, content, "已清理")
			}
		})
	}
}

func TestCITransferIsolation(t *testing.T) {
	id := uuid.New()
	d := &DockerfileBuild{Builder: "builder", Publisher: "server", ContextBucket: "private-bucket"}
	r := Run{ID: id, ProjectID: uuid.New(), TeamID: uuid.New(), WorkflowName: WorkflowName(id), Configuration: Config{Dockerfile: d}}
	require.Equal(t, 64<<20, d.MaxCompressedBytes())
	key := transferKey(r)
	for _, id := range []uuid.UUID{r.TeamID, r.ProjectID, r.ID} {
		require.Contains(t, key, id.String())
	}
	wf := buildWorkflow(r, 12)
	data, err := json.Marshal(wf)
	require.NoError(t, err)
	for _, invalid := range []string{"X-Amz-", "private-bucket", "-src-", "secretKeyRef"} {
		require.NotContains(t, string(data), invalid)
	}
	templates := wf["spec"].(object)["templates"].([]object)
	build := templates[1]
	init := build["initContainers"].([]object)[0]
	require.Equal(t, []string{"/rock-server", "ci-fetch"}, init["command"])
	require.Contains(t, fmt.Sprint(init["volumeMounts"]), "/transfer")
	require.NotContains(t, fmt.Sprint(build["container"]), "/transfer")
	require.NotContains(t, fmt.Sprint(templates[2]), "-context")
}

func TestDownloadContext(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, "/ok", 302)
		case "/huge":
			w.Header().Set("Content-Length", fmt.Sprint(maxTransferBytes+1))
		case "/ok":
			fmt.Fprint(w, "source")
		default:
			w.WriteHeader(http.StatusForbidden)
		}
	}))
	defer server.Close()
	var out bytes.Buffer
	sum := fmt.Sprintf("%x", sha256.Sum256([]byte("source")))
	require.NoError(t, downloadContext(t.Context(), server.URL+"/ok", sum, &out))
	require.Equal(t, "source", out.String())
	for _, path := range []string{"/redirect", "/huge", "/denied"} {
		out.Reset()
		require.Error(t, downloadContext(t.Context(), server.URL+path+"?token=secret", sum, &out))
		require.Empty(t, out.Bytes())
	}
	require.Error(t, downloadContext(t.Context(), server.URL+"/ok", "wrong", &out))
}

func TestDockerfileWorkflowSeparatesBuildAndPublish(t *testing.T) {
	id := uuid.New()
	r := Run{ID: id, WorkflowName: WorkflowName(id), Configuration: Config{
		Namespace: "rock-dev", Environment: map[string]string{"registry": "harbor.example"},
		Dockerfile: &DockerfileBuild{Builder: "builder", Publisher: "publisher", Target: "harbor.example/team/api:test"},
	}}
	spec := buildWorkflow(r, 2)["spec"].(object)
	require.Equal(t, false, spec["automountServiceAccountToken"])
	require.Equal(t, "rock-workflow-executor", spec["serviceAccountName"])
	templates := spec["templates"].([]object)
	steps := templates[0]["steps"].([][]object)
	require.Equal(t, "build", steps[0][0]["template"])
	require.Equal(t, "publish", steps[1][0]["template"])
	build, err := json.Marshal(templates[1])
	require.NoError(t, err)
	require.Contains(t, string(build), r.WorkflowName+"-src-01")
	require.Contains(t, string(build), "--no-push")
	require.NotContains(t, string(build), "secretName")
	require.NotContains(t, string(build), r.WorkflowName+"-push")
	publish, err := json.Marshal(templates[2])
	require.NoError(t, err)
	require.Contains(t, string(publish), r.WorkflowName+"-push")
	require.NotContains(t, string(publish), r.WorkflowName+"-src-")
	require.Contains(t, string(publish), r.Configuration.Dockerfile.Target)
}

func TestDockerfileRequestBounds(t *testing.T) {
	d := DockerfileRequest{Image: "app-server", Grant: uuid.NewString(), Context: "services/app", Tree: "sha256:" + strings.Repeat("a", 64)}
	require.True(t, d.Valid())
	for _, image := range []string{"../app", "other/app", "app:latest", "app@sha256:123"} {
		invalid := d
		invalid.Image = image
		require.False(t, invalid.Valid())
	}
	for _, path := range []string{"../app", "/app", `..\app`, "app\n"} {
		invalid := d
		invalid.Context = path
		require.False(t, invalid.Valid())
	}
}
