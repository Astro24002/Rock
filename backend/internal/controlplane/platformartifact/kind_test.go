package platformartifact

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestHarborMixedTags(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `[
		  {"type":"IMAGE","artifact_type":"application/vnd.docker.container.image.v1+json","media_type":"application/vnd.docker.container.image.v1+json","tags":[{"name":"1.0.0"},{"name":"prod"}]},
		  {"type":"IMAGE","artifact_type":"application/vnd.oci.image.config.v1+json","tags":[{"name":"v2"}]},
		  {"type":"CHART","artifact_type":"application/vnd.cncf.helm.config.v1+json","tags":[{"name":"0.2.0"}]},
		  {"type":"IMAGE","media_type":"application/vnd.cncf.helm.config.v1+json","tags":[{"name":"latest"}]},
		  {"type":"OTHER","artifact_type":"example/other","tags":[{"name":"ignore"}]},
		  {"type":"IMAGE","tags":null}
		]`)
	}))
	defer srv.Close()
	a := Access{Endpoint: srv.URL}
	for kind, want := range map[string][]string{"image": {"1.0.0", "prod", "v2"}, "helm": {"0.2.0", "latest"}} {
		tags, err := a.HarborTags(t.Context(), "shared/api", kind)
		require.NoError(t, err)
		require.Equal(t, want, tags)
	}
}
