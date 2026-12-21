package artifact

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/opencontainers/go-digest"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/projectci"
)

func TestCheckManifest(t *testing.T) {
	config := fmt.Sprintf(`"size":2,"digest":%q`, digest.FromString("{}"))
	manifest := `{"schemaVersion":2,"config":{"mediaType":"application/vnd.oci.image.config.v1+json",` + config + `},"layers":[]}`
	index := `{"schemaVersion":2,"manifests":[{"mediaType":"` + ociManifest + `","platform":{"os":"linux","architecture":"amd64"},` + config + `}]}`
	for _, tc := range []struct {
		name   string
		status int
		reason string
		retry  bool
	}{
		{"valid", 200, "", false}, {"index", 200, "", false}, {"bad config", 200, "INVALID_MANIFEST", false}, {"wrong media", 200, "INVALID_MANIFEST", false},
		{"wrong digest", 200, "DIGEST_MISMATCH", false}, {"wrong header", 200, "DIGEST_MISMATCH", false}, {"large", 200, "MANIFEST_TOO_LARGE", false},
		{"revoked", 401, "REGISTRY_DENIED", false}, {"missing", 404, "MANIFEST_MISSING", false}, {"redirect", 302, "REGISTRY_ERROR", false},
		{"busy", 429, "REGISTRY_ERROR", true}, {"offline", 503, "REGISTRY_ERROR", true}, {"timeout", 200, "REGISTRY_UNREACHABLE", true},
		{"namespace", 200, "REGISTRY_CHANGED", false}, {"version", 200, "REGISTRY_CHANGED", false}, {"team", 200, "REGISTRY_CHANGED", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data, media := manifest, ociManifest
			switch tc.name {
			case "bad config":
				data = strings.Replace(manifest, "sha256:", "bad:", 1)
			case "index":
				data, media = index, ociIndex
			case "wrong media":
				media = "text/plain"
			}
			claim := Claim{TeamID: uuid.New(), RegistryKey: "default", RegistryVersion: 1, Namespace: "team", Repository: "team/app", Digest: digest.FromString(data).String()}
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.reason == "REGISTRY_CHANGED" {
					t.Error("unexpected network request")
				}
				if r.URL.Path != "/v2/team/app/manifests/"+claim.Digest {
					t.Error("unexpected path")
					return
				}
				if u, p, ok := r.BasicAuth(); !ok || u != "reader" || p != "private" {
					t.Error("missing credentials")
				}
				w.Header().Set("Content-Type", media)
				if tc.name == "wrong header" {
					w.Header().Set("Docker-Content-Digest", digest.FromString("other").String())
				}
				if tc.name == "redirect" {
					w.Header().Set("Location", "/unexpected")
				}
				if tc.name == "timeout" {
					<-r.Context().Done()
					return
				}
				w.WriteHeader(tc.status)
				switch tc.name {
				case "wrong digest":
					fmt.Fprint(w, "private")
				case "large":
					fmt.Fprint(w, strings.Repeat("x", maxManifest+1))
				default:
					fmt.Fprint(w, data)
				}
			}))
			defer server.Close()
			claim.RegistryHost = strings.TrimPrefix(server.URL, "https://")
			cfg := projectci.TeamRegistry{TeamID: claim.TeamID.String(), Endpoint: server.URL, Username: "reader", Category: "image", RegistryKey: "default", Version: 1}
			ctx := context.Background()
			switch tc.name {
			case "namespace":
				claim.Namespace = "tea"
			case "version":
				cfg.Version++
			case "team":
				cfg.TeamID = uuid.NewString()
			case "timeout":
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, 80*time.Millisecond)
				defer cancel()
			}
			result := (&Controller{Transport: server.Client().Transport}).check(ctx, claim, cfg, []byte("private"))
			require.Equal(t, tc.reason, result.Reason)
			require.Equal(t, tc.retry, result.Retry)
			require.Equal(t, tc.reason == "", result.Availability == "available")
		})
	}
}
