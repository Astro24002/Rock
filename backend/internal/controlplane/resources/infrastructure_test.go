package resources

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const secretGrant = `[{"secret_metadata":true,"team_id":"` + teamID + `","uid":"` + nsUID + `","namespace":"dev"}]`
const configPage = `{"kind":"PartialObjectMetadataList","apiVersion":"meta.k8s.io/v1","items":[{
  "metadata":{"name":"item","namespace":"dev","uid":"` + podUID + `","creationTimestamp":"2026-01-01T00:00:00Z",
    "deletionTimestamp":"2026-12-22T00:00:00Z","annotations":{"kubectl.kubernetes.io/last-applied-configuration":"private"},
    "labels":{"private":"value"},"managedFields":[{"manager":"private"}]},
  "type":"private","stringData":{"private":"private"},"data":{"private":"private"},"binaryData":{"private":"private"},
  "spec":{"externalName":"private"},"status":{"loadBalancer":{"ingress":[{"hostname":"private"}]}}
}]}`

func TestConfigMetadataOnly(t *testing.T) {
	for _, kind := range []string{"secrets", "configmaps"} {
		t.Run(kind, func(t *testing.T) {
			r := testReader(t, func(w http.ResponseWriter, req *http.Request) {
				if req.URL.Path == nsPath {
					io.WriteString(w, activeNS)
					return
				}
				assert.Equal(t, nsPath+"/"+kind+"?limit=100", req.RequestURI)
				io.WriteString(w, configPage)
			})
			if kind == "secrets" {
				writeFixture(t, r.policy, secretGrant)
			}
			items, err := r.ListInfrastructure(t.Context(), testTeam, "dev", kind)
			require.NoError(t, err)
			view, err := json.Marshal(items)
			require.NoError(t, err)
			require.JSONEq(t, `[{"uid":"`+podUID+`","name":"item","created":"2026-01-01T00:00:00Z","terminating":true}]`, string(view))
		})
	}
}

func TestInfrastructureDenyBeforeContact(t *testing.T) {
	r := noRequests(t)
	for _, tc := range []struct {
		ns, kind string
		err      error
	}{
		{"dev", "secrets/item", ErrKind},
		{"dev", "endpoints", ErrKind}, {"dev", "persistentvolumes", ErrKind}, {"dev", "services?watch=true", ErrKind},
		{"prod", "ingresses", ErrDenied}, {"prod", "secrets", ErrDenied},
	} {
		items, err := r.ListInfrastructure(t.Context(), testTeam, tc.ns, tc.kind)
		require.ErrorIs(t, err, tc.err)
		require.Nil(t, items)
	}
}

func TestInfrastructureDetailFields(t *testing.T) {
	var src infrastructureObject
	require.NoError(t, json.Unmarshal([]byte(`{"spec":{"tls":[{"hosts":["web.example"],"secretName":"private-tls"}],"volumeMode":"Block","ipFamilies":["IPv4"],"internalTrafficPolicy":"Cluster","externalTrafficPolicy":"Local","sessionAffinity":"ClientIP"}}`), &src))
	_, ingress := src.view("ingresses")
	require.Equal(t, []string{"web.example"}, ingress.TLSHosts)
	raw, err := json.Marshal(ingress)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "private-tls")
	_, svc := src.view("services")
	require.Equal(t, "ClientIP", svc.SessionAffinity)
	require.Equal(t, "Local", svc.ExternalPolicy)
	require.Equal(t, "Cluster", svc.InternalPolicy)
	require.Equal(t, []string{"IPv4"}, svc.IPFamilies)
	_, pvc := src.view("persistentvolumeclaims")
	require.Equal(t, "Block", pvc.VolumeMode)
}

func TestMetadataNeverFallsBack(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		want   error
	}{
		{"unsupported", 406, `{}`, ErrUnavailable},
		{"full list", 200, strings.Replace(configPage, "PartialObjectMetadataList", "SecretList", 1), ErrUnavailable},
		{"wrong API", 200, strings.Replace(configPage, "meta.k8s.io/v1", "v1", 1), ErrUnavailable},
		{"wrong scope", 200, strings.Replace(configPage, `"dev"`, `"prod"`, 1), ErrUnavailable},
		{"rbac", 403, `{"message":"private"}`, ErrRBAC},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			r := testReader(t, func(w http.ResponseWriter, req *http.Request) {
				if req.URL.Path == nsPath {
					io.WriteString(w, activeNS)
					return
				}
				calls.Add(1)
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			})
			writeFixture(t, r.policy, secretGrant)
			items, err := r.ListInfrastructure(t.Context(), testTeam, "dev", "secrets")
			require.ErrorIs(t, err, tc.want)
			require.Nil(t, items)
			require.EqualValues(t, 1, calls.Load())
		})
	}
}

func TestRevokeSecretMetadataDuringPagination(t *testing.T) {
	var path string
	r := testReader(t, func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == nsPath {
			io.WriteString(w, activeNS)
			return
		}
		if req.URL.Query().Get("continue") == "" {
			io.WriteString(w, strings.Replace(configPage, `"items":`, `"metadata":{"continue":"next"},"items":`, 1))
			return
		}
		assert.NoError(t, os.WriteFile(path, []byte(`[]`), 0600))
		io.WriteString(w, configPage)
	})
	path = r.policy
	writeFixture(t, path, secretGrant)
	items, err := r.ListInfrastructure(t.Context(), testTeam, "dev", "secrets")
	require.ErrorIs(t, err, ErrDenied)
	require.Nil(t, items)
}

func TestNetworkAndStorageViews(t *testing.T) {
	for _, tc := range []struct {
		kind, base, spec, status string
		want                     Infrastructure
	}{
		{"services", "/api/v1", `{"type":"LoadBalancer","clusterIPs":["10.0.0.1","fd00::1"],"externalIPs":["192.0.2.1"],"selector":{"a":"private"},
		"ports":[{"port":80,"targetPort":"http","nodePort":32000,"protocol":"TCP"},{"port":443,"targetPort":8443,"protocol":"TCP"}]}`,
			`{"loadBalancer":{"ingress":[{"hostname":"svc.invalid"}]}}`,
			Infrastructure{ServiceType: "LoadBalancer", ClusterIPs: []string{"10.0.0.1", "fd00::1"}, Addresses: []string{"192.0.2.1", "svc.invalid"}, Ports: []ServicePort{{Port: 80, TargetPort: "http", NodePort: 32000, Protocol: "TCP"}, {Port: 443, TargetPort: "8443", Protocol: "TCP"}}}},
		{"services", "/api/v1", `{"type":"ClusterIP","clusterIP":"None"}`, `{}`, Infrastructure{ServiceType: "ClusterIP", ClusterIPs: []string{"None"}}},
		{"services", "/api/v1", `{"type":"ExternalName","externalName":"example.invalid"}`, `{}`, Infrastructure{ServiceType: "ExternalName", ExternalName: "example.invalid"}},
		{"ingresses", "/apis/networking.k8s.io/v1", `{"ingressClassName":"demo","tls":[{"secretName":"private"}],
		"defaultBackend":{"service":{"name":"default","port":{"number":80}}},
		"rules":[{"host":"test.invalid","http":{"paths":[{"path":"/api","pathType":"Prefix","backend":{"service":{"name":"api","port":{"name":"http"}}}}]}}]}`,
			`{"loadBalancer":{"ingress":[{"ip":"192.0.2.2"}]}}`, Infrastructure{IngressClass: "demo", Addresses: []string{"192.0.2.2"}, Routes: []Route{{Default: true, Service: "default", Port: "80"}, {Host: "test.invalid", Path: "/api", PathType: "Prefix", Service: "api", Port: "http"}}}},
		{"persistentvolumeclaims", "/api/v1", `{"accessModes":["ReadWriteOnce"],"volumeName":"demo","storageClassName":"local","resources":{"requests":{"storage":"2Gi"}}}`,
			`{"phase":"Bound","capacity":{"storage":"4Gi"}}`, Infrastructure{AccessModes: []string{"ReadWriteOnce"}, StorageClass: "local", Volume: "demo", Requested: "2Gi", Capacity: "4Gi", Phase: "Bound"}},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			r := testReader(t, func(w http.ResponseWriter, req *http.Request) {
				if req.URL.Path == nsPath {
					io.WriteString(w, activeNS)
					return
				}
				assert.Equal(t, tc.base+"/namespaces/dev/"+tc.kind+"?limit=100&includeObject=Object", req.RequestURI)
				io.WriteString(w, `{"items":[{"metadata":{"uid":"`+podUID+`","name":"demo","namespace":"dev"},"spec":`+tc.spec+`,"status":`+tc.status+`}]}`)
			})
			items, err := r.ListInfrastructure(t.Context(), testTeam, "dev", tc.kind)
			require.NoError(t, err)
			tc.want.UID, tc.want.Name = uuid.MustParse(podUID), "demo"
			require.Equal(t, []Infrastructure{tc.want}, items)
		})
	}
}
