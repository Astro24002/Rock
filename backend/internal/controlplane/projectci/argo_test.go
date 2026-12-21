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
)

func TestArgoLifecyclePinsCommitAndPreservesTemplate(t *testing.T) {
	in := Input{Run: Run{ID: uuid.New(), ProjectID: uuid.New(), TeamID: uuid.New(), RepositoryURL: "https://git.example/repo.git", Branch: "main", Commit: strings.Repeat("a", 40), Configuration: Config{Namespace: "ci", Template: "build"}}, Token: []byte("argo-test-token")}
	in.Run.WorkflowName = WorkflowName(in.Run.ID)
	var saved argoWorkflow
	creates := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "Bearer argo-test-token", r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(r.URL.Path, "workflow-templates"):
			_, _ = w.Write([]byte(`{"metadata":{"name":"build","uid":"template-uid","resourceVersion":"7"},"spec":{"entrypoint":"test","arguments":{"parameters":[{"name":"commit","value":"mutable"},{"name":"custom","valueFrom":{"configMapKeyRef":{"name":"ci","key":"value"}},"description":"keep"}],"artifacts":[{"name":"source"}]},"templates":[{"name":"test","container":{"image":"example/test:1"}}]}}`))
		case r.Method == http.MethodPost:
			var body struct {
				Workflow argoWorkflow `json:"workflow"`
			}
			require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			saved = body.Workflow
			saved.Metadata.UID = "workflow-uid"
			saved.Status.Phase = "Running"
			creates++
			_ = json.NewEncoder(w).Encode(saved)
		case strings.HasSuffix(r.URL.Path, "/terminate"):
			saved.Status.Phase = "Failed"
			saved.Spec["shutdown"] = json.RawMessage(`"Terminate"`)
			_ = json.NewEncoder(w).Encode(saved)
		case strings.HasSuffix(r.URL.Path, "/log"):
			_, _ = w.Write([]byte("{\"result\":{\"podName\":\"test\",\"content\":\"passed argo-test-token\"}}\n"))
		default:
			if saved.Metadata.Name == "" {
				w.WriteHeader(404)
				return
			}
			_ = json.NewEncoder(w).Encode(saved)
		}
	}))
	defer server.Close()
	in.Run.Configuration.ServerURL = server.URL
	client := NewArgoClient(server.Client().Transport)
	result, err := client.Ensure(context.Background(), in)
	require.NoError(t, err)
	require.Equal(t, "running", result.Status)
	require.Equal(t, "template-uid:7", result.TemplateVersion)
	require.Contains(t, string(saved.Spec["arguments"]), `"valueFrom"`)
	require.Contains(t, string(saved.Spec["arguments"]), `"description":"keep"`)
	require.Contains(t, string(saved.Spec["arguments"]), `"artifacts"`)
	require.NotContains(t, string(saved.Spec["arguments"]), "mutable")
	require.Contains(t, string(saved.Spec["templates"]), "example/test:1")
	_, err = client.Ensure(context.Background(), in)
	require.NoError(t, err)
	require.Equal(t, 1, creates, "reconciliation must reuse the deterministic Workflow")
	logs, err := client.Logs(context.Background(), in)
	require.NoError(t, err)
	require.Equal(t, "test  passed [redacted]", logs)
	saved.Status.Phase = "Succeeded"
	ApplyTeamRegistry(&in.Run.Configuration, &TeamRegistry{Category: "image", Endpoint: "https://registry.example", Version: 1}, "team")
	saved.Status.Outputs.Parameters = []argoParameter{{Name: "artifact_reference", Value: "registry.example/team/app"}, {Name: "artifact_digest", Value: "sha256:" + strings.Repeat("b", 64)}}
	result, err = client.Observe(context.Background(), in)
	require.NoError(t, err)
	require.Equal(t, "succeeded", result.Status)
	require.Equal(t, ArtifactCandidate, result.ArtifactStatus)
	require.NotEmpty(t, result.ArtifactDigest)
	saved.Status.Outputs.Parameters[1].Value = "invalid"
	result, err = client.Observe(context.Background(), in)
	require.NoError(t, err)
	require.Empty(t, result.ArtifactReference)
	in.Run.CancelRequested = true
	saved.Status.Phase = "Failed"
	result, err = client.Observe(context.Background(), in)
	require.NoError(t, err)
	require.Equal(t, "failed", result.Status, "a prior failure is not a confirmed cancellation")
	result, err = client.Cancel(context.Background(), in)
	require.NoError(t, err)
	require.Equal(t, "canceled", result.Status)
	saved.Metadata.Labels["rock.dev/team-id"] = uuid.NewString()
	_, err = client.Observe(context.Background(), in)
	require.ErrorIs(t, err, ErrRemote)
	_, err = client.Logs(context.Background(), in)
	require.ErrorIs(t, err, ErrRemote)
}

func TestArgoRejectsRedirectAndSanitizesProviderErrors(t *testing.T) {
	for _, status := range []int{302, 401, 500} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Location", "https://example.invalid/capture")
				w.WriteHeader(status)
				_, _ = w.Write([]byte("provider error: private-token"))
			}))
			defer server.Close()
			in := Input{Run: Run{Configuration: Config{ServerURL: server.URL, Namespace: "ci", Template: "build"}}, Token: []byte("private-token")}
			err := NewArgoClient(server.Client().Transport).Check(context.Background(), in)
			require.Error(t, err)
			require.NotContains(t, err.Error(), "private-token")
			if status == 401 {
				require.ErrorIs(t, err, ErrRemoteDenied)
			} else {
				require.ErrorIs(t, err, ErrRemote)
			}
		})
	}
}

func TestTemplateValidationReportsMissingEntrypointAndInputs(t *testing.T) {
	for _, tc := range []struct {
		name, spec, want string
		valid            bool
	}{
		{"missing-entrypoint", `{"templates":[{"name":"deploy"}]}`, "spec.entrypoint", false},
		{"missing-parameters", `{"entrypoint":"deploy","templates":[{"name":"deploy","inputs":{"parameters":[{"name":"application"},{"name":"repo-url"}]}}]}`, "application, repo-url", false},
		{"missing-named-template", `{"entrypoint":"absent","templates":[{"name":"deploy"}]}`, "有效执行入口", false},
		{"defaults-and-reserved", `{"entrypoint":"build","arguments":{"parameters":[{"name":"application","value":"configured"}]},"templates":[{"name":"build","inputs":{"parameters":[{"name":"application"},{"name":"commit"},{"name":"repository"},{"name":"optional","default":"value"}]}}]}`, "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var template argoWorkflow
			require.NoError(t, json.Unmarshal([]byte(`{"spec":`+tc.spec+`}`), &template))
			err := validateTemplate(template)
			if tc.valid {
				require.NoError(t, err)
			} else {
				require.ErrorIs(t, err, ErrTemplateInvalid)
				require.Contains(t, TemplateErrorMessage(err), tc.want)
			}
		})
	}
}

func TestControllerFailsInvalidTemplateWithoutCreatingWorkflow(t *testing.T) {
	posts := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			posts++
		}
		if strings.Contains(r.URL.Path, "workflow-templates") {
			_, _ = w.Write([]byte(`{"metadata":{"name":"deploy"},"spec":{"templates":[{"name":"deploy"}]}}`))
			return
		}
		w.WriteHeader(404)
	}))
	defer server.Close()
	store := &controllerStore{in: Input{Run: Run{Configuration: Config{ServerURL: server.URL, Template: "deploy"}, Result: Result{Status: "pending"}}, Token: []byte("secret")}}
	controller := Controller{Store: store, Client: NewArgoClient(server.Client().Transport)}
	require.NoError(t, controller.Once(context.Background()))
	require.Equal(t, "failed", store.result.Status)
	require.Equal(t, "CI_TEMPLATE_INVALID", store.result.ErrorCode)
	require.Contains(t, store.result.ErrorMessage, "spec.entrypoint")
	require.NotNil(t, store.result.FinishedAt)
	require.Equal(t, 0, posts)
}

func TestControllerFailsArgoValidationRejection(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"code":3,"message":"private-token must never be persisted"}`))
			return
		}
		if strings.Contains(r.URL.Path, "workflow-templates") {
			_, _ = w.Write([]byte(`{"metadata":{"name":"build"},"spec":{"entrypoint":"build","templates":[{"name":"build","container":{"image":"test"}}]}}`))
			return
		}
		w.WriteHeader(404)
	}))
	defer server.Close()
	store := &controllerStore{in: Input{Run: Run{Configuration: Config{ServerURL: server.URL, Template: "build"}, Result: Result{Status: "pending"}}, Token: []byte("private-token")}}
	controller := Controller{Store: store, Client: NewArgoClient(server.Client().Transport)}
	require.NoError(t, controller.Once(context.Background()))
	require.Equal(t, "failed", store.result.Status)
	require.Equal(t, "CI_TEMPLATE_INVALID", store.result.ErrorCode)
	require.NotContains(t, store.result.ErrorMessage, "private-token")
}

func TestArgoNeverRecreatesAnAlreadyObservedWorkflow(t *testing.T) {
	requests := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		require.Equal(t, http.MethodGet, r.Method)
		w.WriteHeader(404)
	}))
	defer server.Close()
	in := Input{Run: Run{Configuration: Config{ServerURL: server.URL}, Result: Result{Status: "running", WorkflowUID: "deleted-workflow"}}, Token: []byte("secret")}
	_, err := NewArgoClient(server.Client().Transport).Ensure(context.Background(), in)
	require.ErrorIs(t, err, ErrRemoteMissing)
	require.Equal(t, 1, requests)
}

type controllerStore struct {
	in     Input
	err    error
	result Result
	next   time.Time
}

func (s *controllerStore) ClaimProjectCI(context.Context, time.Time) (Claim, error) {
	return Claim{}, nil
}
func (s *controllerStore) LoadProjectCIInput(context.Context, uuid.UUID) (Input, error) {
	return s.in, s.err
}
func (s *controllerStore) ObserveProjectCI(_ context.Context, _ Claim, r Result, next, _ time.Time) error {
	s.result, s.next = r, next
	return nil
}

func TestControllerRetainsRunningStateOnOutageAndClearsToken(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) }))
	defer server.Close()
	store := &controllerStore{in: Input{Run: Run{Configuration: Config{ServerURL: server.URL}, Result: Result{Status: "running", WorkflowUID: "existing"}}, Token: []byte("secret")}}
	controller := Controller{Store: store, Client: NewArgoClient(server.Client().Transport)}
	require.NoError(t, controller.Once(context.Background()))
	require.Equal(t, "running", store.result.Status)
	require.Equal(t, "existing", store.result.WorkflowUID)
	require.Equal(t, "ARGO_UNAVAILABLE", store.result.ErrorCode)
	require.Greater(t, time.Until(store.next), 29*time.Second)
	require.Equal(t, make([]byte, 6), store.in.Token)
}

func TestControllerCancelsBeforeWorkflowCreation(t *testing.T) {
	requests := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		require.Equal(t, http.MethodGet, r.Method)
		w.WriteHeader(404)
	}))
	defer server.Close()
	store := &controllerStore{in: Input{Run: Run{CancelRequested: true, Configuration: Config{ServerURL: server.URL}, Result: Result{Status: "pending"}}, Token: []byte("secret")}}
	controller := Controller{Store: store, Client: NewArgoClient(server.Client().Transport)}
	require.NoError(t, controller.Once(context.Background()))
	require.Equal(t, "canceled", store.result.Status)
	require.Equal(t, 1, requests)
}
