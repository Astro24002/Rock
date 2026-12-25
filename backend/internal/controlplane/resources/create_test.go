package resources

import (
	"context"
	"encoding/json"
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
	plan          ResourceSubmission
}

func (s *testSubmissions) CreationGrant(context.Context, uuid.UUID, string) (Grant, error) {
	return s.grant, nil
}
func (s *testSubmissions) SavePreflight(_ context.Context, plan *ResourceSubmission) error {
	s.plan = *plan
	return nil
}
func (s *testSubmissions) ClaimPreflight(_ context.Context, plan ResourceSubmission) error {
	if s.plan.Digest != "" && s.plan.Digest != plan.Digest {
		return ErrPlan
	}
	return nil
}
func (s *testSubmissions) FinishCreation(_ context.Context, _ uuid.UUID, status, items string) error {
	s.status, s.items = status, items
	return nil
}

func TestNormalizeManifestBoundaries(t *testing.T) {
	for _, key := range []string{"annotations", "ownerReferences", "finalizers"} {
		doc := objectMap{"kind": "ConfigMap", "apiVersion": "v1", "metadata": objectMap{"name": "demo", key: objectMap{"custom": "private"}}}
		_, _, err := prepareManifest(doc, Grant{Namespace: "dev"})
		require.ErrorContains(t, err, "metadata."+key)
		require.NotContains(t, err.Error(), "private")
	}
	doc := objectMap{"kind": "ConfigMap", "apiVersion": "v1", "metadata": objectMap{"name": "demo", "labels": objectMap{"uid": "keep"}}, "data": objectMap{"status": "keep", "managedFields": "keep"}}
	_, _, err := prepareManifest(doc, Grant{Namespace: "dev"})
	require.NoError(t, err)
	require.Equal(t, "keep", child(child(doc, "metadata"), "labels")["uid"])
	require.Equal(t, objectMap{"status": "keep", "managedFields": "keep"}, doc["data"])
}

func TestPreflightReturnsOnlyNormalizedRequest(t *testing.T) {
	const source = `{"apiVersion":"networking.k8s.io/v1","kind":"Ingress",
		"metadata":{"name":"demo-push-ingress","uid":"old","resourceVersion":"5","generation":1,"creationTimestamp":null,"managedFields":[{}],"annotations":{"kubectl.kubernetes.io/last-applied-configuration":"old-manifest"}},
		"spec":{"ingressClassName":"higress-community","rules":[{"host":"app.example.invalid","http":{"paths":[{"path":"/push","pathType":"Prefix","backend":{"service":{"name":"demo-push-service","port":{"number":3010}}}}]}}],"tls":[{"hosts":["app.example.invalid"],"secretName":"demo-tls"}]},
		"status":{"loadBalancer":{"ingress":[{"ip":"192.0.2.1"}]}}}`
	var ingress objectMap
	require.NoError(t, json.Unmarshal([]byte(source), &ingress))
	secret := objectMap{"apiVersion": "v1", "kind": "Secret", "metadata": objectMap{"name": "demo"}, "data": objectMap{"key": "aGlkZGVu"}, "stringData": objectMap{"pass": "do-not-echo"}}
	requests := make(chan []byte, 4)
	r := testAPIReader(t, func(w http.ResponseWriter, req *http.Request) {
		if req.Method == "GET" {
			io.WriteString(w, activeNS)
			return
		}
		body, err := io.ReadAll(req.Body)
		assert.NoError(t, err)
		requests <- body
		var doc objectMap
		assert.NoError(t, json.Unmarshal(body, &doc))
		child(doc, "metadata")["uid"] = podUID
		doc["status"] = "cluster-injected"
		w.WriteHeader(201)
		json.NewEncoder(w).Encode(doc)
	})
	store := &testSubmissions{grant: Grant{Namespace: "dev", Team: testTeam, UID: uuid.MustParse(nsUID), Revision: uuid.New()}}
	creator := Creator{Reader: r, Store: store}
	actor, member := uuid.New(), uuid.New()
	submit := func(input CreationRequest) CreationResult {
		out, err := creator.Submit(t.Context(), testTeam, actor, member, "dev", input, func() error { return nil })
		require.NoError(t, err)
		return out
	}
	out := submit(CreationRequest{Documents: []objectMap{ingress, secret}})
	require.NotNil(t, out.PlanID)
	require.Len(t, out.Preview, 2)
	require.Equal(t, []string{"status", "metadata.uid", "metadata.resourceVersion", "metadata.generation", "metadata.creationTimestamp", "metadata.managedFields", "metadata.annotations[kubectl.kubernetes.io/last-applied-configuration]"}, out.Items[0].Removed)
	require.Equal(t, objectMap{"name": "demo-push-ingress", "namespace": "dev"}, out.Preview[0]["metadata"])
	require.NotContains(t, out.Preview[0], "status")
	require.Equal(t, "[redacted]", child(out.Preview[1], "stringData")["pass"])
	raw, err := json.Marshal(out)
	require.NoError(t, err)
	for _, marker := range []string{"old-manifest", "192.0.2.1", "cluster-injected", "do-not-echo", "aGlkZGVu"} {
		require.NotContains(t, string(raw)+store.plan.Items, marker)
	}
	require.NotContains(t, store.plan.Items, "demo-push-service")
	created := submit(CreationRequest{Documents: []objectMap{out.Preview[0], secret}, PlanID: out.PlanID})
	require.Empty(t, created.Preview)
	require.Equal(t, "created", created.Items[1].Status)
	require.Len(t, requests, 4)
	first, second := <-requests, <-requests
	require.Contains(t, string(first), `"number":3010`)
	require.Contains(t, string(first), `"path":"/push"`)
	require.Contains(t, string(first), `"secretName":"demo-tls"`)
	require.Contains(t, string(second), "do-not-echo")
	require.Equal(t, first, <-requests)
	require.Equal(t, second, <-requests)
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
