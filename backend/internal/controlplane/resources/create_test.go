package resources

import (
	"context"
	"io"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestManifestBoundaries(t *testing.T) {
	g := Grant{Namespace: "dev"}
	manifest := func(kind string) objectMap {
		return objectMap{"apiVersion": "v1", "kind": kind, "metadata": objectMap{"name": "demo"}}
	}
	secret := manifest("Secret")
	_, _, err := prepareManifest(secret, g)
	require.NoError(t, err)
	secret["type"] = "kubernetes.io/service-account-token"
	_, _, err = prepareManifest(secret, g)
	require.Error(t, err)
	wrong := manifest("ConfigMap")
	child(wrong, "metadata")["namespace"] = "other"
	for _, doc := range []objectMap{wrong, manifest("Namespace"), manifest("RoleBinding"), manifest("Pod")} {
		_, _, err := prepareManifest(doc, g)
		require.Error(t, err)
	}
	for _, field := range []string{"serviceAccountName", "hostNetwork", "hostPID", "automountServiceAccountToken", "cOntainers", "volumes", "privileged", "probe", "env", "reserved", "valid"} {
		t.Run(field, func(t *testing.T) {
			c := objectMap{"name": "app", "image": "demo"}
			pod := objectMap{"containers": []any{c}}
			template := objectMap{"spec": pod}
			doc := manifest("Deployment")
			doc["apiVersion"], doc["spec"] = "apps/v1", objectMap{"template": template}
			switch field {
			case "volumes":
				pod[field] = []any{objectMap{"hostPath": objectMap{"path": "/"}}}
			case "privileged":
				c["securityContext"] = objectMap{field: true}
			case "probe":
				c["readinessProbe"] = objectMap{"httpGet": objectMap{"hOst": "elsewhere"}}
			case "env":
				c[field] = []any{objectMap{"valueFrom": objectMap{"secretKeyRef": objectMap{}}}}
			case "reserved":
				template["metadata"] = objectMap{"labels": objectMap{"app.kubernetes.io/name": "rock"}}
			case "valid":
			default:
				pod[field] = true
			}
			_, body, err := prepareManifest(doc, g)
			if field != "valid" {
				require.Error(t, err)
				return
			}
			require.NoError(t, err)
			for _, expected := range []string{`"namespace":"dev"`, `"automountServiceAccountToken":false`, `"allowPrivilegeEscalation":false`, `"drop":["ALL"]`} {
				require.Contains(t, string(body), expected)
			}
		})
	}
}

type testSubmissions struct {
	SubmissionStore
	grant         Grant
	status, items string
}

func (s *testSubmissions) CreationGrant(context.Context, uuid.UUID, string) (Grant, error) {
	return s.grant, nil
}
func (*testSubmissions) ClaimPreflight(context.Context, ResourceSubmission) error { return nil }
func (s *testSubmissions) FinishCreation(_ context.Context, _ uuid.UUID, status, items string) error {
	s.status, s.items = status, items
	return nil
}

func TestCreateStopsAfterFailure(t *testing.T) {
	for _, failure := range []string{"conflict", "revoked", "unknown"} {
		t.Run(failure, func(t *testing.T) {
			var writes atomic.Int32
			r := testAPIReader(t, func(w http.ResponseWriter, req *http.Request) {
				if req.Method == "GET" {
					assert.Equal(t, nsPath, req.RequestURI)
					io.WriteString(w, activeNS)
					return
				}
				assert.Equal(t, "POST", req.Method)
				assert.Equal(t, nsPath+"/configmaps?fieldValidation=Strict", req.RequestURI)
				if writes.Add(1) == 1 {
					w.WriteHeader(201)
					io.WriteString(w, `{"metadata":{"namespace":"dev","name":"one","uid":"`+podUID+`"}}`)
					return
				}
				if failure == "unknown" {
					w.WriteHeader(503)
				} else {
					w.WriteHeader(409)
				}
				io.WriteString(w, "private error")
			})
			store := &testSubmissions{grant: Grant{Namespace: "dev", Team: testTeam, UID: uuid.MustParse(nsUID), Revision: uuid.New()}}
			id := uuid.New()
			input := CreationRequest{PlanID: &id}
			for _, name := range []string{"one", "two", "three"} {
				input.Documents = append(input.Documents, objectMap{"apiVersion": "v1", "kind": "ConfigMap", "metadata": objectMap{"name": name}})
			}
			out, err := (&Creator{Reader: r, Store: store}).Submit(t.Context(), testTeam, uuid.New(), uuid.New(), "dev", input, func() error {
				if failure == "revoked" && writes.Load() > 0 {
					return ErrDenied
				}
				return nil
			})
			require.NoError(t, err)
			require.Equal(t, "created", out.Items[0].Status)
			require.Equal(t, "skipped", out.Items[2].Status)
			require.NotContains(t, store.items, "private error")
			if failure == "revoked" {
				require.EqualValues(t, 1, writes.Load())
			} else {
				require.EqualValues(t, 2, writes.Load())
			}
			if failure == "unknown" {
				require.Equal(t, "unknown", store.status)
			} else {
				require.Equal(t, "partial", store.status)
			}
		})
	}
}
