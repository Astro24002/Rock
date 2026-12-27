package platformartifact

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
)

// Each tag can point at a different kind, even in the same repository.
func ManifestKind(body io.Reader) string {
	var manifest struct {
		SchemaVersion           int
		ArtifactType, MediaType string
		Config                  struct{ MediaType string }
		Manifests               []struct {
			Platform struct{ OS, Architecture string }
		}
	}
	if json.NewDecoder(io.LimitReader(body, 2<<20)).Decode(&manifest) != nil || manifest.SchemaVersion != 2 {
		return "unknown"
	}
	kind := manifest.ArtifactType
	if kind == "" {
		kind = manifest.Config.MediaType
	}
	if kind != "" {
		return mediaKind(kind)
	}
	switch {
	case manifest.MediaType == "application/vnd.docker.distribution.manifest.list.v2+json":
		return "image"
	case manifest.MediaType == "application/vnd.oci.image.index.v1+json":
		for _, child := range manifest.Manifests {
			p := child.Platform
			if p.OS != "" && p.OS != "unknown" && p.Architecture != "" && p.Architecture != "unknown" {
				return "image"
			}
		}
	}
	return "unknown"
}

func mediaKind(media string) string {
	switch {
	case strings.HasPrefix(media, "application/vnd.cncf.helm."):
		return "helm"
	case media == "application/vnd.oci.image.config.v1+json", media == "application/vnd.docker.container.image.v1+json":
		return "image"
	default:
		return "other"
	}
}

const ManifestAccept = "application/vnd.oci.image.manifest.v1+json, application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.v2+json, application/vnd.docker.distribution.manifest.list.v2+json"

func (a Access) TagsOfKind(ctx context.Context, repo, category string, tags []string) ([]string, error) {
	reg, err := a.registry()
	if err != nil || !ValidPath(repo) {
		return nil, ErrRegistry
	}
	tr, err := a.authenticated(ctx, reg, "", reg.Repo(repo).Scope(transport.PullScope))
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, tag := range tags {
		if _, _, err := Parse(reg.RegistryStr()+"/"+repo+":"+tag, false); err != nil {
			continue
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.Endpoint+"/v2/"+repo+"/manifests/"+tag, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", ManifestAccept)
		resp, err := tr.RoundTrip(req)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			if resp.StatusCode == http.StatusNotFound {
				continue
			}
			return nil, ErrRegistry
		}
		kind := ManifestKind(resp.Body)
		resp.Body.Close()
		if kind == category {
			out = append(out, tag)
		}
	}
	return out, nil
}
