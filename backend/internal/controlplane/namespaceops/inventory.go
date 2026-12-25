package namespaceops

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/google/uuid"
)

type Inventory struct {
	Counts map[string]int
	Digest string
}

type groupVersion struct{ GroupVersion, Version string }
type resourceList struct {
	Kind, GroupVersion string
	Resources          []struct {
		Name       string
		Namespaced *bool
		Verbs      []string
	}
}

// Enumerate each group/resource once, including resources served only in a
// non-preferred version. The metrics API exposes projections, not stored objects.
func (c *Client) discover(ctx context.Context) (map[string]string, error) {
	var groups struct {
		Kind   string
		Groups []struct {
			Name     string
			Versions []groupVersion
		}
	}
	if c.request(ctx, "GET", "/apis", nil, "application/json", &groups) != nil || groups.Kind != "APIGroupList" || len(groups.Groups) == 0 {
		return nil, ErrUnavailable
	}
	paths := map[string]string{}
	read := func(base, group, gv string) error {
		var list resourceList
		if c.request(ctx, "GET", base, nil, "application/json", &list) != nil || list.Kind != "APIResourceList" || list.GroupVersion != gv || len(list.Resources) == 0 {
			return ErrUnavailable
		}
		for _, r := range list.Resources {
			if strings.Contains(r.Name, "/") {
				continue
			}
			if r.Namespaced == nil || !ValidName(r.Name) || r.Verbs == nil {
				return ErrUnavailable
			}
			if !*r.Namespaced {
				continue
			}
			if !slices.Contains(r.Verbs, "list") {
				if slices.Contains(r.Verbs, "delete") || slices.Contains(r.Verbs, "deletecollection") {
					return ErrUnavailable
				}
				continue
			}
			key := r.Name + group
			if paths[key] == "" {
				paths[key] = base + "/namespaces/%s/" + r.Name
			}
		}
		return nil
	}
	if err := read("/api/v1", "", "v1"); err != nil {
		return nil, err
	}
	for _, g := range groups.Groups {
		if g.Name == "metrics.k8s.io" {
			continue
		}
		if len(g.Versions) == 0 || len(g.Name) > 253 {
			return nil, ErrUnavailable
		}
		for _, label := range strings.Split(g.Name, ".") {
			if !ValidName(label) {
				return nil, ErrUnavailable
			}
		}
		for _, v := range g.Versions {
			if !ValidName(v.Version) || v.GroupVersion != g.Name+"/"+v.Version {
				return nil, ErrUnavailable
			}
			if err := read("/apis/"+v.GroupVersion, "."+g.Name, v.GroupVersion); err != nil {
				return nil, err
			}
		}
	}
	for _, key := range []string{"pods", "services", "persistentvolumeclaims", "secrets", "configmaps", "deployments.apps", "statefulsets.apps", "daemonsets.apps", "jobs.batch", "cronjobs.batch", "ingresses.networking.k8s.io"} {
		if paths[key] == "" {
			return nil, ErrUnavailable
		}
	}
	return paths, nil
}

const metadataList = "application/json;as=PartialObjectMetadataList;g=meta.k8s.io;v=v1"

type metadataPage struct {
	APIVersion, Kind string
	Metadata         struct {
		Continue           string
		RemainingItemCount int
	}
	Items json.RawMessage
}

type metadataItem struct {
	Metadata struct {
		Name, Namespace, ResourceVersion string
		UID                              uuid.UUID
	}
}

func (c *Client) Inventory(ctx context.Context, name string, uid uuid.UUID) (Inventory, error) {
	if err := c.Verify(ctx, name, uid, true); err != nil {
		return Inventory{}, err
	}
	paths, err := c.discover(ctx)
	if err != nil {
		return Inventory{}, err
	}
	counts := map[string]int{}
	var entries []string
	for key, path := range paths {
		base := fmt.Sprintf(path, name) + "?limit=100"
		next := base
		entries = append(entries, key)
		seen := map[uuid.UUID]bool{}
		for pages := 0; next != ""; pages++ {
			var p metadataPage
			// K3s encodes empty metadata lists as null. A missing field must still fail.
			var items []metadataItem
			if pages >= 100 || c.request(ctx, "GET", next, nil, metadataList, &p) != nil || p.APIVersion != "meta.k8s.io/v1" || p.Kind != "PartialObjectMetadataList" || json.Unmarshal(p.Items, &items) != nil || len(items) > 100 {
				return Inventory{}, ErrUnavailable
			}
			for _, obj := range items {
				m := obj.Metadata
				if len(entries) >= 50000 || m.Namespace != name || m.Name == "" || m.UID == uuid.Nil || seen[m.UID] || m.ResourceVersion == "" {
					return Inventory{}, ErrUnavailable
				}
				seen[m.UID] = true
				entries = append(entries, key+":"+m.UID.String()+":"+m.ResourceVersion)
				counts[key]++
			}
			next = ""
			if p.Metadata.Continue != "" {
				next = base + "&continue=" + url.QueryEscape(p.Metadata.Continue)
			} else if p.Metadata.RemainingItemCount != 0 {
				return Inventory{}, ErrUnavailable
			}
		}
	}
	if err := c.Verify(ctx, name, uid, true); err != nil {
		return Inventory{}, err
	}
	slices.Sort(entries)
	h := sha256.New()
	for _, entry := range entries {
		fmt.Fprintf(h, "%d:%s", len(entry), entry)
	}
	return Inventory{Counts: counts, Digest: hex.EncodeToString(h.Sum(nil))}, nil
}
