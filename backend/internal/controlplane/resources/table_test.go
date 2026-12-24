package resources

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const tableStart = `{"kind":"Table","apiVersion":"meta.k8s.io/v1","columnDefinitions":`

func TestNativeTable(t *testing.T) {
	r := testReader(t, func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == nsPath {
			io.WriteString(w, activeNS)
			return
		}
		assert.Equal(t, tableAccept+",application/json", req.Header.Get("Accept"))
		assert.Equal(t, "Object", req.URL.Query().Get("includeObject"))
		switch req.URL.Path {
		case "/apis/apps/v1/namespaces/dev/deployments":
			io.WriteString(w, tableStart+`[{"name":"Name"},{"name":"Available"},{"name":"Selector","priority":1}],"rows":[{"cells":["api",0,"app=api,zone in (a,b)"],"object":{"metadata":{"uid":"`+podUID+`","name":"api","namespace":"dev"},"spec":{"replicas":3}}}]}`)
		case eventPath:
			io.WriteString(w, tableStart+`[{"name":"Source"},{"name":"Message"}],"rows":[{"cells":["kubelet, worker-1","Started container"],"object":`+podEvent+`},{"cells":["hidden","hidden"],"object":`+strings.ReplaceAll(podEvent, "dev", "prod")+`}]}`)
		}
	})
	items, err := r.List(t.Context(), testTeam, "dev", "deployments")
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Equal(t, 3, items[0].Desired)
	require.Equal(t, []WideCell{{"NAME", "api"}, {"AVAILABLE", "0"}, {"SELECTOR", "app=api,zone in (a,b)"}}, items[0].Wide)
	events, err := r.ListEvents(t.Context(), testTeam, "dev")
	require.NoError(t, err)
	require.Len(t, events, 1)
	require.Equal(t, []WideCell{{"SOURCE", "kubelet, worker-1"}, {"MESSAGE", "Started container"}}, events[0].Wide)
}

func TestSecretTableMetadataOnly(t *testing.T) {
	const page = tableStart + `[{"name":"Name"},{"name":"Type"},{"name":"Data"},{"name":"Age"}],"rows":[{"cells":["api","Opaque",1,"3h"],"object":{"metadata":{"uid":"` + podUID + `","name":"api","namespace":"dev"},"data":{"hidden":"private"}}}]}`
	for _, body := range []string{page, strings.Replace(page, "Data", "Password", 1), strings.Replace(page, `,1,`, `,"private",`, 1), strings.Replace(page, "dev", "prod", 1), strings.Replace(page, `"api"`, `"other"`, 1)} {
		r := testReader(t, func(w http.ResponseWriter, req *http.Request) {
			if req.URL.Path == nsPath {
				io.WriteString(w, activeNS)
				return
			}
			assert.Equal(t, tableAccept+","+metadataList, req.Header.Get("Accept"))
			assert.Empty(t, req.URL.Query().Get("includeObject"))
			io.WriteString(w, body)
		})
		items, err := r.ListInfrastructure(t.Context(), testTeam, "dev", "secrets")
		if body != page {
			require.ErrorIs(t, err, ErrUnavailable)
			require.Empty(t, items)
			continue
		}
		require.NoError(t, err)
		require.Equal(t, []WideCell{{"NAME", "api"}, {"TYPE", "Opaque"}, {"DATA", "1"}, {"AGE", "3h"}}, items[0].Wide)
		raw, err := json.Marshal(items)
		require.NoError(t, err)
		require.NotContains(t, string(raw), "private")
	}
}
