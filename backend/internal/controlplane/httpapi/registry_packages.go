package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"rock/internal/controlplane/projectci"
)

type registryPackage struct {
	Tag  string `json:"tag"`
	Kind string `json:"kind"`
}

var registryTag = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,127}$`)

func registryPackages(ctx context.Context, cfg projectci.TeamRegistry, password []byte, repo string, tags []string) []registryPackage {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	packages := make([]registryPackage, len(tags))
	var workers sync.WaitGroup
	jobs := make(chan int)
	for range min(4, len(tags)) {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for i := range jobs {
				packages[i] = registryPackage{Tag: tags[i], Kind: "unknown"}
				if ctx.Err() == nil && registryTag.MatchString(tags[i]) {
					packages[i].Kind = manifestKind(ctx, client, cfg, password, repo, tags[i])
				}
			}
		}()
	}
	for i := range tags {
		jobs <- i
	}
	close(jobs)
	workers.Wait()
	return packages
}

func manifestKind(ctx context.Context, client *http.Client, cfg projectci.TeamRegistry, password []byte, repo, tag string) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cfg.Endpoint+"/v2/"+repo+"/manifests/"+tag, nil)
	if err != nil {
		return "unknown"
	}
	req.Header.Set("Accept", "application/vnd.oci.image.manifest.v1+json, application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.v2+json, application/vnd.docker.distribution.manifest.list.v2+json")
	if cfg.Username != "" {
		req.SetBasicAuth(cfg.Username, string(password))
	}
	resp, err := client.Do(req)
	if err != nil {
		return "unknown"
	}
	defer resp.Body.Close()
	var manifest struct {
		SchemaVersion           int
		ArtifactType, MediaType string
		Config                  struct{ MediaType string }
		Manifests               []struct {
			Platform struct{ OS, Architecture string }
		}
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&manifest) != nil || manifest.SchemaVersion != 2 {
		return "unknown"
	}
	kind := manifest.ArtifactType
	if kind == "" {
		kind = manifest.Config.MediaType
	}
	switch {
	case strings.HasPrefix(kind, "application/vnd.cncf.helm."):
		return "helm"
	case kind == "application/vnd.oci.image.config.v1+json", kind == "application/vnd.docker.container.image.v1+json":
		return "image"
	case kind != "":
		return "other"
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
