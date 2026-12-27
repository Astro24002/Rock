package platformartifact

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

// Harbor can require system-wide privileges for /v2/_catalog. Its repository
// API instead lists the public and private repositories visible to this account.
func (a Access) IsHarbor(ctx context.Context) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.Endpoint+"/v2/", nil)
	if err != nil {
		return false, err
	}
	resp, err := (registryTransport{origin: a.Endpoint}).RoundTrip(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	return strings.Contains(resp.Header.Get("WWW-Authenticate"), `service="harbor-registry"`), nil
}

type HarborRepository struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Updated string `json:"update_time"`
	Count   int    `json:"artifact_count"`
}

func (r HarborRepository) Revision() string {
	return fmt.Sprintf("typed:%d:%s:%d", r.ID, r.Updated, r.Count)
}

// Generate page URLs locally. Never forward the platform credentials to a Link URL.
func harborPages[T any](ctx context.Context, a Access, path string) ([]T, error) {
	if err := a.Validate(); err != nil {
		return nil, err
	}
	var items []T
	tr := registryTransport{origin: a.Endpoint}
	for page := 1; ; page++ {
		addr := a.Endpoint + "/api/v2.0/" + path + "&page_size=100&page=" + strconv.Itoa(page)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, addr, nil)
		if err != nil {
			return nil, err
		}
		if a.Username != "" {
			req.SetBasicAuth(a.Username, string(a.Password))
		}
		resp, err := tr.RoundTrip(req)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			return nil, fmt.Errorf("Harbor API status %d", resp.StatusCode)
		}
		var batch []T
		err = json.NewDecoder(io.LimitReader(resp.Body, 32<<20)).Decode(&batch)
		resp.Body.Close()
		if err != nil || batch == nil {
			return nil, ErrRegistry
		}
		items = append(items, batch...)
		total, err := strconv.Atoi(resp.Header.Get("X-Total-Count"))
		if len(batch) == 0 || err == nil && len(items) >= total || err != nil && len(batch) < 100 {
			return items, nil
		}
	}
}

func (a Access) HarborRepositories(ctx context.Context, namespaces []string) ([]HarborRepository, error) {
	const list = "repositories?sort=-update_time,-id"
	if len(namespaces) == 0 {
		return harborPages[HarborRepository](ctx, a, list)
	}
	var repos []HarborRepository
	for _, project := range namespaces {
		if !ValidPath(project) || strings.Contains(project, "/") {
			return nil, ErrReference
		}
		items, err := harborPages[HarborRepository](ctx, a, "projects/"+url.PathEscape(project)+"/"+list)
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			if strings.HasPrefix(item.Name, project+"/") {
				repos = append(repos, item)
			}
		}
	}
	sort.SliceStable(repos, func(i, j int) bool { return repos[i].Updated > repos[j].Updated })
	return repos, nil
}

func (a Access) HarborTags(ctx context.Context, repo, category string) ([]string, error) {
	project, image, ok := strings.Cut(repo, "/")
	if !ok || !ValidPath(repo) {
		return nil, ErrReference
	}
	// Harbor expects nested repository separators to be double URL encoded.
	path := "projects/" + project + "/repositories/" + url.PathEscape(url.PathEscape(image)) + "/artifacts?with_tag=true&with_label=false"
	type artifact struct {
		Type         string `json:"type"`
		ArtifactType string `json:"artifact_type"`
		MediaType    string `json:"media_type"`
		Tags         []struct {
			Name string `json:"name"`
		} `json:"tags"`
	}
	artifacts, err := harborPages[artifact](ctx, a, path)
	if err != nil {
		return nil, err
	}
	tags := []string{}
	var unresolved []string
	for _, item := range artifacts {
		kind := ""
		switch {
		case mediaKind(item.ArtifactType) == "helm", mediaKind(item.MediaType) == "helm", item.Type == "CHART", item.Type == "HELM":
			kind = "helm"
		case mediaKind(item.ArtifactType) == "image", mediaKind(item.MediaType) == "image", item.Type == "IMAGE":
			kind = "image"
		case item.ArtifactType != "":
			kind = "other"
		}
		for _, tag := range item.Tags {
			if tag.Name == "" {
				continue
			}
			if kind == "" {
				unresolved = append(unresolved, tag.Name)
			} else if kind == category {
				tags = append(tags, tag.Name)
			}
		}
	}
	if len(unresolved) > 0 {
		matched, err := a.TagsOfKind(ctx, repo, category, unresolved)
		if err != nil {
			return nil, err
		}
		tags = append(tags, matched...)
	}
	sort.Strings(tags)
	return tags, nil
}
