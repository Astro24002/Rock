package projectci

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	oci "rock/internal/controlplane/platformartifact"
)

type recoveryStore struct {
	cancelAt string
	canceled bool
}

func (s *recoveryStore) AuthorizeBuild(context.Context, Run) error { return nil }

func (s *recoveryStore) BuildSource(context.Context, Run) ([]byte, error) {
	s.canceled = s.cancelAt == "source"
	return []byte("test context"), nil
}

func (s *recoveryStore) BuildAccess(context.Context, Run) (oci.Access, error) {
	s.canceled = s.cancelAt == "push"
	return oci.Access{}, nil
}

func recoveryRun() Run {
	id := uuid.New()
	return Run{ID: id, WorkflowName: WorkflowName(id), TeamID: uuid.New(), ProjectID: uuid.New(),
		Configuration: Config{Namespace: "trial", Dockerfile: &DockerfileBuild{Target: "registry.example/team/api:test"}},
		Result:        Result{Status: "pending"}}
}

func recoveryWorkflow(r Run) object {
	wf := buildWorkflow(r, 1)
	meta := wf["metadata"].(object)
	meta["uid"], meta["resourceVersion"] = "original", "123"
	wf["status"] = object{"phase": "Running"}
	return wf
}

func TestNativeRecoveryPinsUIDBeforeContext(t *testing.T) {
	r := recoveryRun()
	var created, secrets int
	wf := recoveryWorkflow(r)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch {
		case req.Method == "GET" && strings.HasSuffix(req.URL.Path, r.WorkflowName):
			if created == 0 {
				w.WriteHeader(404)
				return
			}
			_ = json.NewEncoder(w).Encode(wf)
		case req.Method == "POST" && strings.HasSuffix(req.URL.Path, "/workflows"):
			created++
			w.WriteHeader(504) // API server accepted the object but the client lost the receipt.
		case req.Method == "POST" && strings.HasSuffix(req.URL.Path, "/secrets"):
			secrets++
			w.WriteHeader(201)
		default:
			t.Errorf("unexpected %s %s", req.Method, req.URL.Path)
			w.WriteHeader(403)
		}
	}))
	defer srv.Close()
	k := kubeAPI{client: srv.Client(), endpoint: srv.URL}
	next := func() (Result, error) {
		return (Native{Store: &recoveryStore{}}).reconcileWorkflow(t.Context(), Input{Run: r}, k)
	}
	_, err := next()
	require.ErrorIs(t, err, ErrRemote)
	r.Result, err = next()
	require.NoError(t, err)
	require.True(t, r.ContextPending)
	require.Equal(t, "original", r.WorkflowUID)
	require.Zero(t, secrets)
	r.Result, err = next()
	require.NoError(t, err)
	require.False(t, r.ContextPending)
	_, err = next()
	require.NoError(t, err)
	require.Equal(t, 1, created)
	require.Equal(t, 1, secrets)
}

func TestNativeCancelAndReplacement(t *testing.T) {
	for _, scenario := range []string{"source", "push", "cancel", "terminating", "canceled", "replacement", "missing"} {
		t.Run(scenario, func(t *testing.T) {
			r := recoveryRun()
			store := &recoveryStore{cancelAt: scenario}
			wf := recoveryWorkflow(r)
			if scenario != "source" {
				r.WorkflowUID = "original"
				r.Status = "running"
			}
			switch scenario {
			case "push":
				wf["status"].(object)["nodes"] = object{"build": object{"displayName": "build", "type": "Pod", "phase": "Succeeded"}}
			case "replacement":
				wf["metadata"].(object)["uid"] = "other"
				r.CancelRequested = true
			case "cancel", "terminating", "canceled":
				r.CancelRequested = true
				if scenario != "cancel" {
					wf["spec"].(object)["shutdown"] = "Terminate"
				}
				if scenario == "canceled" {
					wf["status"].(object)["phase"] = "Failed"
				}
			}
			var patches int
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				switch req.Method {
				case "GET":
					if scenario == "source" || scenario == "missing" || strings.Contains(req.URL.Path, "/secrets/") {
						w.WriteHeader(404)
						return
					}
					_ = json.NewEncoder(w).Encode(wf)
				case "PATCH":
					patches++
					var patch object
					if json.NewDecoder(req.Body).Decode(&patch) != nil || patch["metadata"].(object)["uid"] != "original" || patch["metadata"].(object)["resourceVersion"] != "123" || patch["spec"].(object)["shutdown"] != "Terminate" {
						t.Error("unbound cancellation")
					}
				default:
					t.Errorf("unexpected %s %s", req.Method, req.URL.Path)
					w.WriteHeader(403)
				}
			}))
			defer srv.Close()
			in := Input{Run: r, CanDispatch: func(context.Context) bool { return !store.canceled }}
			res, err := (Native{Store: store}).reconcileWorkflow(t.Context(), in, kubeAPI{client: srv.Client(), endpoint: srv.URL})
			require.NoError(t, err)
			require.Equal(t, scenario == "cancel", patches == 1)
			switch scenario {
			case "source", "push":
				require.True(t, store.canceled)
				require.Equal(t, r.Status, res.Status)
			case "canceled":
				require.Equal(t, "canceled", res.Status)
			case "replacement", "missing":
				require.Equal(t, "failed", res.Status)
				require.Equal(t, "original", res.WorkflowUID)
			default:
				require.Equal(t, "running", res.Status)
			}
		})
	}
}
