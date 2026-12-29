package projectci

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

func TestPipelineTemplateBinding(t *testing.T) {
	t.Setenv("ROCK_SOURCE_ROOT", t.TempDir())
	t.Setenv("ROCK_CI_S3_BUCKET", "test")
	resources := map[string]object{}
	pins := map[string]string{}
	for _, name := range pipelineResources {
		resources[name] = object{"entrypoint": name}
		pins[name] = strings.TrimPrefix(specDigest(resources[name]), "sha256:")
	}
	encoded, err := json.Marshal(pins)
	require.NoError(t, err)
	t.Setenv("ROCK_CI_TEMPLATE_HASHES", string(encoded))
	var drift bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		name := strings.TrimPrefix(req.URL.Path, "/apis/argoproj.io/v1alpha1/namespaces/dev/workflowtemplates/")
		spec := resources[name]
		if drift && name == "rock-check-v1" {
			spec = object{"entrypoint": "changed"}
		}
		_ = json.NewEncoder(w).Encode(object{"spec": spec})
	}))
	defer server.Close()
	k := kubeAPI{client: server.Client(), endpoint: server.URL}
	id := uuid.New()
	d := &DockerfileBuild{ContextBucket: "test", PipelineTemplate: ContainerPipeline, PipelineDigest: PipelineDigest(), Target: "registry.example/team/app:1"}
	require.NotEmpty(t, d.PipelineDigest)
	r := Run{ID: id, WorkflowName: WorkflowName(id), Configuration: Config{Namespace: "dev", Template: ContainerPipeline, Dockerfile: d}}
	require.NoError(t, k.checkPipeline(t.Context(), r))
	raw, err := json.Marshal(buildWorkflow(r, 1))
	require.NoError(t, err)
	var wf argoWorkflow
	require.NoError(t, json.Unmarshal(raw, &wf))
	require.True(t, matchesWorkflow(wf, r))
	require.NotContains(t, wf.Spec, "templates")
	wf.Spec["workflowTemplateRef"] = json.RawMessage(`{"name":"rock-container-build-v1","clusterScope":true}`)
	require.False(t, matchesWorkflow(wf, r))
	drift = true
	require.ErrorIs(t, k.checkPipeline(t.Context(), r), ErrPlanChanged)
	t.Setenv("ROCK_CI_TEMPLATE_HASHES", "{}")
	require.Empty(t, PipelineDigest())
	require.ErrorIs(t, k.checkPipeline(t.Context(), r), ErrPlanChanged)
}

func TestPipelineStepProjection(t *testing.T) {
	id := uuid.New()
	d := &DockerfileBuild{PipelineTemplate: ContainerPipeline}
	run := Run{ID: id, WorkflowName: WorkflowName(id), Configuration: Config{Namespace: "dev", Template: ContainerPipeline, Dockerfile: d}}
	wf := buildWorkflow(run, 1)
	hex := strings.Repeat("a", 64)
	io := object{"parameters": []argoParameter{{Name: "digest", Value: hex}, {Name: "helper", Value: "private-helper"}},
		"result": "private-result", "artifacts": []object{{"url": "private-url"}}}
	nodes := object{}
	for _, name := range []string{"prepare", "check", "build", "publish", "unknown"} {
		nodes[name] = object{"type": "Pod", "displayName": name, "phase": "Succeeded", "inputs": io, "outputs": io}
	}
	nodes["failed"] = object{"type": "Pod", "displayName": "prepare", "phase": "Failed", "outputs": io}
	wf["status"] = object{"nodes": nodes}
	raw, err := json.Marshal(wf)
	require.NoError(t, err)
	result, err := decodeWorkflow(raw, run)
	require.NoError(t, err)
	require.Len(t, result.Steps, len(nodes))
	for _, step := range result.Steps {
		expected := map[string]string{"check": "sha256:" + hex, "build": "sha256:" + hex}
		require.Equal(t, expected[step.ID], step.InputContextDigest)
		expected = map[string]string{"prepare": "sha256:" + hex, "check": "sha256:" + hex}
		require.Equal(t, expected[step.ID], step.OutputContextDigest)
	}
	projected, err := json.Marshal(result)
	require.NoError(t, err)
	require.NotContains(t, string(projected), "private-")
	d.PipelineTemplate = ""
	legacy, err := decodeWorkflow(raw, run)
	require.NoError(t, err)
	for _, step := range legacy.Steps {
		require.Empty(t, step.InputContextDigest)
		require.Empty(t, step.OutputContextDigest)
	}
	for _, values := range [][]argoParameter{{{Name: "digest", Value: "private"}}, {{Name: "digest", Value: hex}, {Name: "digest", Value: hex}}} {
		raw, err := json.Marshal(object{"parameters": values})
		require.NoError(t, err)
		require.Empty(t, contextDigest(raw))
	}
}

func TestContextComponent(t *testing.T) {
	for _, name := range []string{"Dockerfile", "README", "../Dockerfile", "/Dockerfile"} {
		var b bytes.Buffer
		gz := gzip.NewWriter(&b)
		writer := tar.NewWriter(gz)
		require.NoError(t, writer.WriteHeader(&tar.Header{Name: name, Size: 1, Typeflag: tar.TypeReg}))
		_, err := writer.Write([]byte("x"))
		require.NoError(t, err)
		require.NoError(t, writer.Close())
		require.NoError(t, gz.Close())
		digest := fmt.Sprintf("%x", sha256.Sum256(b.Bytes()))
		err = checkContext(bytes.NewReader(b.Bytes()), digest)
		require.Equal(t, name == "Dockerfile", err == nil)
		require.Error(t, checkContext(bytes.NewReader(b.Bytes()), strings.Repeat("0", 64)))
	}
}
