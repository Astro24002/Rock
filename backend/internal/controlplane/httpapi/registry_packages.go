package httpapi

import (
	"context"
	"net/http"
	"regexp"
	"slices"
	"sync"
	"time"

	oci "rock/internal/controlplane/platformartifact"
	"rock/internal/controlplane/projectci"
)

type registryPackage struct {
	Tag  string `json:"tag"`
	Kind string `json:"kind"`
}

var registryTag = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,127}$`)

func registryPackages(ctx context.Context, cfg projectci.TeamRegistry, password []byte, repo string, tags []string) ([]registryPackage, error) {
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
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	for _, pkg := range packages {
		if pkg.Kind == "" {
			return nil, errRegistryDenied
		}
	}
	return slices.DeleteFunc(packages, func(p registryPackage) bool {
		return p.Kind != cfg.Category
	}), nil
}

func manifestKind(ctx context.Context, client *http.Client, cfg projectci.TeamRegistry, password []byte, repo, tag string) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cfg.Endpoint+"/v2/"+repo+"/manifests/"+tag, nil)
	if err != nil {
		return "unknown"
	}
	req.Header.Set("Accept", oci.ManifestAccept)
	if cfg.Username != "" {
		req.SetBasicAuth(cfg.Username, string(password))
	}
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return "unknown"
	}
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	return oci.ManifestKind(resp.Body)
}
