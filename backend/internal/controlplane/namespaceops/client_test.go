package namespaceops

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testClient(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	s := httptest.NewTLSServer(h)
	t.Cleanup(s.Close)
	return &Client{http: s.Client(), endpoint: s.URL, installation: "rock-system", token: []byte("test-token")}
}

func TestNamespaceCreateDeleteFence(t *testing.T) {
	ctx := t.Context()
	uid, op := uuid.New(), uuid.New()
	requests := make(chan string, 4)
	c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "Bearer test-token", r.Header.Get("Authorization"))
		requests <- r.Method
		switch r.Method {
		case "POST":
			assert.Equal(t, namespaces, r.URL.Path)
			var n namespace
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&n))
			assert.Equal(t, "demo-dev", n.Metadata.Name)
			assert.Equal(t, op.String(), n.Metadata.Labels[OperationLabel])
			w.WriteHeader(201)
			fmt.Fprintf(w, `{"kind":"Namespace","apiVersion":"v1","metadata":{"name":"demo-dev","uid":"%s","labels":{"rock.dev/creation-operation":"%s"}},"status":{"phase":"Active"}}`, uid, op)
		case "DELETE":
			assert.Equal(t, namespaces+"/demo-dev", r.URL.Path)
			var payload struct {
				Kind          string
				Preconditions struct{ UID uuid.UUID }
			}
			assert.NoError(t, json.NewDecoder(r.Body).Decode(&payload))
			assert.Equal(t, "DeleteOptions", payload.Kind)
			assert.Equal(t, uid, payload.Preconditions.UID)
			w.WriteHeader(202)
		default:
			t.Errorf("unexpected request: %s", r.Method)
		}
	})
	for _, name := range []string{"rock-system", "default", "kube-system", "kube-public", "kube-node-lease", "cattle-system", "../demo-dev", strings.Repeat("a", 64)} {
		_, err := c.Create(ctx, name, op)
		require.ErrorIs(t, err, ErrReserved)
		require.ErrorIs(t, c.Delete(ctx, name, uid), ErrReserved)
	}
	require.ErrorIs(t, c.Delete(ctx, "demo-dev", uuid.Nil), ErrChanged)
	got, err := c.Create(ctx, "demo-dev", op)
	require.NoError(t, err)
	require.Equal(t, uid, got)
	require.NoError(t, c.Delete(ctx, "demo-dev", uid))
	require.Len(t, requests, 2)
}

func TestNamespaceStrictResponses(t *testing.T) {
	for _, tc := range []struct {
		code int
		body string
		want error
	}{
		{403, `{"reason":"Forbidden"}`, ErrUnavailable},
		{404, `not found`, ErrUnavailable},
		{404, `{"kind":"Status","reason":"NotFound","details":{"name":"different","kind":"namespaces"}}`, ErrUnavailable},
		{404, `{"kind":"Status","reason":"NotFound","details":{"name":"demo-dev","kind":"namespaces"}}`, ErrAbsent},
		{409, `{"kind":"Status","reason":"AlreadyExists","details":{"name":"demo-dev","kind":"namespaces"}}`, ErrExists},
		{201, `{"kind":"Namespace","apiVersion":"v1","metadata":{"name":"demo-dev"}}`, ErrUnavailable},
		{200, `{"kind":"Namespace","apiVersion":"v1","metadata":{"name":"demo-dev","uid":"` + uuid.NewString() + `"}}`, ErrChanged},
	} {
		c := testClient(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(tc.code); fmt.Fprint(w, tc.body) })
		if tc.code == 201 || tc.code == 409 {
			_, err := c.Create(t.Context(), "demo-dev", uuid.New())
			require.ErrorIs(t, err, tc.want)
		} else {
			require.ErrorIs(t, c.Verify(t.Context(), "demo-dev", uuid.New(), false), tc.want)
		}
	}
}

func TestInventoryDiscoveryPaginationAndDrift(t *testing.T) {
	uid, obj := uuid.New(), uuid.New()
	groups := map[string][]string{"apps/v1": {"deployments", "daemonsets", "statefulsets"}, "batch/v1": {"jobs", "cronjobs"}, "networking.k8s.io/v1": {"ingresses"}, "extra.example/v1": {"widgets"}}
	read := func(mode string) (Inventory, error) {
		c := testClient(t, func(w http.ResponseWriter, r *http.Request) {
			assert.Equal(t, "GET", r.Method)
			switch path := r.URL.Path; path {
			case namespaces + "/demo-dev":
				fmt.Fprintf(w, `{"apiVersion":"v1","kind":"Namespace","status":{"phase":"Active"},"metadata":{"name":"demo-dev","uid":"%s"}}`, uid)
			case "/apis":
				var list []any
				for gv := range groups {
					list = append(list, map[string]any{"name": strings.Split(gv, "/")[0], "versions": []groupVersion{{gv, "v1"}}})
				}
				json.NewEncoder(w).Encode(map[string]any{"kind": "APIGroupList", "groups": list})
			default:
				if strings.Contains(path, "/namespaces/") {
					assert.Equal(t, metadataList, r.Header.Get("Accept"))
					if strings.HasSuffix(path, "/widgets") {
						if mode == "forbidden" {
							w.WriteHeader(403)
							return
						}
						if mode == "missing" {
							fmt.Fprint(w, `{"kind":"PartialObjectMetadataList","apiVersion":"meta.k8s.io/v1"}`)
							return
						}
						if r.URL.Query().Get("continue") == "" {
							fmt.Fprint(w, `{"kind":"PartialObjectMetadataList","apiVersion":"meta.k8s.io/v1","metadata":{"continue":"a+b"},"items":[]}`)
							return
						}
						assert.Equal(t, "a+b", r.URL.Query().Get("continue"))
						fmt.Fprintf(w, `{"kind":"PartialObjectMetadataList","apiVersion":"meta.k8s.io/v1","items":[{"metadata":{"namespace":"demo-dev","name":"private","uid":"%s","resourceVersion":"%s"}}]}`, obj, mode)
						return
					}
					fmt.Fprint(w, `{"kind":"PartialObjectMetadataList","apiVersion":"meta.k8s.io/v1","items":null}`)
					return
				}
				gv := strings.TrimPrefix(path, "/apis/")
				names := groups[gv]
				if path == "/api/v1" {
					gv = "v1"
					names = []string{"pods", "configmaps", "secrets", "persistentvolumeclaims", "services"}
				}
				var all []any
				for _, n := range names {
					all = append(all, map[string]any{"name": n, "namespaced": true, "verbs": []string{"list"}})
				}
				json.NewEncoder(w).Encode(map[string]any{"kind": "APIResourceList", "groupVersion": gv, "resources": all})
			}
		})
		return c.Inventory(t.Context(), "demo-dev", uid)
	}
	a, err := read("1")
	require.NoError(t, err)
	require.Equal(t, map[string]int{"widgets.extra.example": 1}, a.Counts)
	b, err := read("1")
	require.NoError(t, err)
	require.Equal(t, a, b)
	b, err = read("2")
	require.NoError(t, err)
	require.NotEqual(t, a.Digest, b.Digest)
	for _, mode := range []string{"forbidden", "missing"} {
		_, err := read(mode)
		require.ErrorIs(t, err, ErrUnavailable)
	}
}
