package resources

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPanorama(t *testing.T) {
	pod, svc, config, rs := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	var configCalls atomic.Int32
	r := testReader(t, func(w http.ResponseWriter, req *http.Request) {
		switch path.Base(req.URL.Path) {
		case "dev":
			io.WriteString(w, activeNS)
		case "daemonsets":
			w.WriteHeader(403)
		case "replicasets":
			fmt.Fprintf(w, `{"items":[{"metadata":{"namespace":"dev","name":"api","uid":%q}}]}`, rs)
		case "pods":
			fmt.Fprintf(w, `{"items":[{"metadata":{"namespace":"dev","name":"api","uid":%q,"labels":{"app":"private-label"},"ownerReferences":[{"controller":true,"kind":"ReplicaSet","name":"api","uid":%q}]},"spec":{"volumes":[{"configMap":{"name":"private-map"}},{"secret":{"secretName":"private-missing"}}]}},
			{"metadata":{"namespace":"dev","name":"old","uid":%q,"ownerReferences":[{"controller":true,"kind":"ReplicaSet","name":"api","uid":%q}]}}]}`, pod, rs, uuid.New(), uuid.New())
		case "services":
			fmt.Fprintf(w, `{"items":[{"metadata":{"namespace":"dev","name":"svc","uid":%q},"spec":{"selector":{"app":"private-label"}}},{"metadata":{"namespace":"dev","name":"none","uid":%q}}]}`, svc, uuid.New())
		case "ingresses":
			fmt.Fprintf(w, `{"items":[{"metadata":{"namespace":"dev","name":"web","uid":%q},"spec":{"defaultBackend":{"service":{"name":"svc"}}}}]}`, uuid.New())
		case "configmaps", "secrets":
			configCalls.Add(1)
			assert.Equal(t, metadataList, req.Header.Get("Accept"))
			items := ""
			if path.Base(req.URL.Path) == "configmaps" {
				items = fmt.Sprintf(`{"metadata":{"name":"private-map","namespace":"dev","uid":%q}}`, config)
			}
			fmt.Fprintf(w, `{"kind":"PartialObjectMetadataList","apiVersion":"meta.k8s.io/v1","items":[%s]}`, items)
		default:
			io.WriteString(w, `{"items":[]}`)
		}
	})
	_, err := r.Panorama(t.Context(), uuid.New(), "dev", ConfigurationAccess{ConfigMaps: true, Secrets: true})
	require.ErrorIs(t, err, ErrDenied)
	for _, allowed := range []bool{false, true} {
		p, err := r.Panorama(t.Context(), testTeam, "dev", ConfigurationAccess{ConfigMaps: allowed, Secrets: allowed})
		require.NoError(t, err)
		require.Equal(t, []string{"daemonsets"}, p.Unavailable)
		require.False(t, p.ObservedAt.IsZero())
		byName := map[string]PanoramaNode{}
		for _, n := range p.Items {
			byName[n.Name] = n
		}
		require.Equal(t, rs, byName["api"].OwnerUID)
		require.Equal(t, uuid.Nil, byName["old"].OwnerUID)
		require.Equal(t, []uuid.UUID{pod}, byName["svc"].Targets)
		require.Empty(t, byName["none"].Targets)
		require.Equal(t, []uuid.UUID{svc}, byName["web"].Targets)
		body, err := json.Marshal(p)
		require.NoError(t, err)
		require.NotContains(t, string(body), "private-label")
		require.NotContains(t, string(body), "private-missing")
		if allowed {
			require.EqualValues(t, 2, configCalls.Load())
			require.Equal(t, []uuid.UUID{config}, byName["api"].Targets)
		} else {
			require.Zero(t, configCalls.Load())
			require.NotContains(t, string(body), "private-map")
			require.Empty(t, byName["api"].Targets)
		}
	}
}

func TestPanoramaNamespaceReplaced(t *testing.T) {
	var checks atomic.Int32
	r := testReader(t, func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == nsPath {
			if checks.Add(1) == 1 {
				io.WriteString(w, activeNS)
			} else {
				w.WriteHeader(404)
			}
			return
		}
		io.WriteString(w, `{"items":[]}`)
	})
	p, err := r.Panorama(t.Context(), testTeam, "dev", ConfigurationAccess{})
	require.ErrorIs(t, err, ErrChanged)
	require.Empty(t, p)
}
