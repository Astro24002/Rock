package resources

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

type Panorama struct {
	Items       []PanoramaNode `json:"items"`
	Unavailable []string       `json:"unavailable"`
	ObservedAt  time.Time      `json:"observed_at"`
}

type PanoramaNode struct {
	TopologyNode
	Restarts int         `json:"restarts,omitempty"`
	Targets  []uuid.UUID `json:"targets,omitempty"`
}

// Only resolved UIDs leave the reader. Never expose selectors, labels or
// references to missing or inaccessible configuration objects.
type panoramaItem struct {
	PanoramaNode
	owner            string
	labels, selector map[string]string
	refs             []string
}

func panoramaWorkload(o object, kind string) (identity, panoramaItem) {
	id, w := o.workload(kind)
	p := panoramaItem{owner: w.Owner, PanoramaNode: PanoramaNode{Restarts: w.Restarts,
		TopologyNode: TopologyNode{UID: w.UID, Name: w.Name, Kind: kind, Status: w.Status, OwnerUID: w.OwnerUID}}}
	if kind == "pods" {
		p.labels = o.Metadata.Labels
		for _, v := range o.Spec.Volumes {
			if name := v.PersistentVolumeClaim.ClaimName; name != "" {
				p.refs = append(p.refs, "persistentvolumeclaims/"+name)
			}
			if name := v.Secret.SecretName; name != "" {
				p.refs = append(p.refs, "secrets/"+name)
			}
			if name := v.ConfigMap.Name; name != "" {
				p.refs = append(p.refs, "configmaps/"+name)
			}
		}
	}
	return id, p
}

func panoramaInfrastructure(o infrastructureObject, kind string) (identity, panoramaItem) {
	id, v := o.view(kind)
	p := panoramaItem{PanoramaNode: PanoramaNode{TopologyNode: TopologyNode{UID: v.UID, Name: v.Name, Kind: kind, Status: v.Phase}}}
	if v.Terminating {
		p.Status = "Terminating"
	}
	if kind == "services" && v.ServiceType != "ExternalName" {
		p.selector = o.Spec.Selector
	}
	for _, route := range v.Routes {
		if route.Service != "" {
			p.refs = append(p.refs, "services/"+route.Service)
		}
	}
	return id, p
}

type ConfigurationAccess struct{ ConfigMaps, Secrets bool }

func (r *Reader) Panorama(ctx context.Context, team uuid.UUID, ns string, access ConfigurationAccess) (Panorama, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	uid, err := r.diagnosticGrant(ctx, team, ns, uuid.Nil)
	if err != nil {
		return Panorama{}, err
	}
	c, err := r.connect(ns)
	if err != nil {
		return Panorama{}, err
	}
	defer c.client.CloseIdleConnections()
	defer clear(c.token)
	if err := c.verify(ctx, ns, uid); err != nil {
		return Panorama{}, err
	}

	kinds := append(topologyKinds("pods"), "services", "ingresses", "persistentvolumeclaims")
	if access.ConfigMaps {
		kinds = append(kinds, "configmaps")
	}
	if access.Secrets {
		kinds = append(kinds, "secrets")
	}
	lists := make([][]panoramaItem, len(kinds))
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	var wg sync.WaitGroup
	slots := make(chan struct{}, 3)
	for i, k := range kinds {
		wg.Go(func() {
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			case <-ctx.Done():
				return
			}
			var err error
			if IsInfrastructure(k) {
				lists[i], err = readPages(ctx, c, ns, k, infrastructureGroups[k], panoramaInfrastructure, nil)
			} else {
				lists[i], err = readPages(ctx, c, ns, k, workloadGroups[k], panoramaWorkload, nil)
			}
			// A forbidden collection is unavailable, not empty. Namespace
			// verification failures always invalidate the entire snapshot.
			if err != nil && !errors.Is(err, ErrRBAC) {
				stop(err)
			}
		})
	}
	wg.Wait()
	if err := context.Cause(ctx); err != nil {
		return Panorama{}, err
	}
	result, err := buildPanorama(kinds, lists)
	if err != nil {
		return Panorama{}, err
	}
	if err := c.verify(ctx, ns, uid); err != nil {
		return Panorama{}, err
	}
	if _, err := r.diagnosticGrant(ctx, team, ns, uid); err != nil {
		return Panorama{}, err
	}
	result.ObservedAt = time.Now().UTC()
	return result, nil
}

func buildPanorama(kinds []string, lists [][]panoramaItem) (Panorama, error) {
	result := Panorama{Items: []PanoramaNode{}, Unavailable: []string{}}
	byID := map[uuid.UUID]TopologyNode{}
	byName := map[string]uuid.UUID{}
	var pods []panoramaItem
	for i, list := range lists {
		if list == nil {
			result.Unavailable = append(result.Unavailable, kinds[i])
		}
		if len(list)+len(byID) > 2500 {
			return Panorama{}, ErrLimit
		}
		slices.SortFunc(list, func(a, b panoramaItem) int { return strings.Compare(a.Name, b.Name) })
		if kinds[i] == "pods" {
			pods = list
		}
		for _, p := range list {
			key := p.Kind + "/" + p.Name
			if byID[p.UID].UID != uuid.Nil || byName[key] != uuid.Nil {
				return Panorama{}, ErrChanged
			}
			byID[p.UID], byName[key] = p.TopologyNode, p.UID
		}
	}
	links := 0
	for _, list := range lists {
		for _, p := range list {
			if parent, ok := byID[p.OwnerUID]; !ok || !(topologyItem{p.TopologyNode, p.owner}).controlledBy(parent) {
				p.OwnerUID = uuid.Nil
			}
			seen := map[uuid.UUID]bool{}
			for _, ref := range p.refs {
				if id := byName[ref]; id != uuid.Nil && !seen[id] {
					seen[id] = true
					p.Targets = append(p.Targets, id)
				}
			}
			if len(p.selector) > 0 {
				for _, pod := range pods {
					if selectsPod(p.selector, pod.labels) {
						p.Targets = append(p.Targets, pod.UID)
					}
				}
			}
			links += len(p.Targets)
			if links > 10000 {
				return Panorama{}, ErrLimit
			}
			result.Items = append(result.Items, p.PanoramaNode)
		}
	}
	return result, nil
}

func selectsPod(selector, labels map[string]string) bool {
	for k, value := range selector {
		if actual, ok := labels[k]; !ok || actual != value {
			return false
		}
	}
	return true
}
