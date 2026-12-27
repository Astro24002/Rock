package httpapi

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/projectci"
)

func TestTeamRegistryMixedTags(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		media := map[string]string{"latest": "application/vnd.cncf.helm.config.v1+json", "1.0.0": "application/vnd.docker.container.image.v1+json", "other": "example/other"}
		fmt.Fprintf(w, `{"schemaVersion":2,"config":{"mediaType":%q}}`, media[r.URL.Path[len("/v2/shared/api/manifests/"):]])
	}))
	defer srv.Close()
	for kind, tag := range map[string]string{"image": "1.0.0", "helm": "latest", "other": "other"} {
		cfg := projectci.TeamRegistry{Endpoint: srv.URL, Category: kind}
		got, err := registryPackages(t.Context(), cfg, nil, "shared/api", []string{"latest", "1.0.0", "other", "missing"})
		require.NoError(t, err)
		require.Equal(t, []registryPackage{{Tag: tag, Kind: kind}}, got)
	}
}
