package resources

import (
	"context"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

type Topology struct {
	NamespaceUID uuid.UUID             `json:"-"`
	Nodes        []TopologyNode        `json:"nodes"`
	Applications []TopologyApplication `json:"applications"`
}

type TopologyNode struct {
	UID        uuid.UUID   `json:"uid"`
	Kind       string      `json:"kind"`
	Name       string      `json:"name"`
	OwnerUID   uuid.UUID   `json:"owner_uid,omitzero"`
	Status     string      `json:"status"`
	Containers []string    `json:"containers,omitempty"`
	Pod        *PodSummary `json:"pod,omitempty"`
}

type PodSummary struct {
	Created  string `json:"created"`
	Phase    string `json:"phase,omitempty"`
	Node     string `json:"node,omitempty"`
	PodIP    string `json:"pod_ip,omitempty"`
	Reason   string `json:"reason,omitempty"`
	Ready    int    `json:"ready"`
	Desired  int    `json:"desired"`
	Restarts int    `json:"restarts"`
}

type TopologyApplication struct {
	ApplicationID uuid.UUID `json:"application_id"`
	Application   string    `json:"application"`
	BindingID     uuid.UUID `json:"binding_id"`
	ReleaseID     uuid.UUID `json:"release_id,omitzero"`
	Version       int       `json:"version,omitempty"`
	Component     string    `json:"component,omitempty"`
}

// Parent collections precede children. A Pod may belong to any of the families.
func topologyKinds(kind string) []string {
	switch kind {
	case "deployments", "replicasets":
		return []string{"deployments", "replicasets", "pods"}
	case "cronjobs", "jobs":
		return []string{"cronjobs", "jobs", "pods"}
	case "daemonsets", "statefulsets":
		return []string{kind, "pods"}
	case "pods":
		return []string{"deployments", "replicasets", "cronjobs", "jobs", "daemonsets", "statefulsets", "pods"}
	}
	return nil
}

type topologyItem struct {
	TopologyNode
	owner string
}

func projectTopology(o object, kind string) (identity, topologyItem) {
	id, w := o.workload(kind)
	n := TopologyNode{UID: w.UID, Name: w.Name, Kind: kind, Status: w.Status, OwnerUID: w.OwnerUID}
	if kind == "pods" {
		n.Pod = &PodSummary{Created: w.Created, Phase: w.Phase, Node: w.Node, PodIP: w.PodIP, Reason: w.Reason, Ready: w.Ready, Desired: w.Desired, Restarts: w.Restarts}
		for _, c := range w.Containers {
			n.Containers = append(n.Containers, c.Name)
		}
	}
	return id, topologyItem{n, w.Owner}
}

func (r *Reader) Topology(ctx context.Context, team uuid.UUID, ns, kind, name string, uid uuid.UUID) (Topology, error) {
	kinds := topologyKinds(kind)
	if kinds == nil {
		return Topology{}, ErrKind
	}
	grants, err := r.grants(ctx, team)
	if err != nil {
		return Topology{}, err
	}
	access, ok := grants[ns]
	if !ok {
		return Topology{}, ErrDenied
	}
	if name == "" || uid == uuid.Nil {
		return Topology{}, ErrChanged
	}
	ctx, stop := context.WithTimeout(ctx, 15*time.Second)
	defer stop()
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	lists := make([][]topologyItem, len(kinds))
	slots := make(chan struct{}, 3)
	var group sync.WaitGroup
	for i, k := range kinds {
		group.Go(func() {
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			case <-ctx.Done():
				return
			}
			items, err := readList(ctx, r, team, ns, k, workloadGroups[k], projectTopology, nil)
			if err != nil {
				cancel(err)
				return
			}
			lists[i] = items
		})
	}
	group.Wait()
	if err := context.Cause(ctx); err != nil {
		return Topology{}, err
	}
	// Individual lists verify their namespace before and after paging. Also
	// pin the grant across the whole fan-out, including queued collections.
	current, err := r.grants(ctx, team)
	if err != nil {
		return Topology{}, err
	}
	if current[ns].UID != access.UID {
		return Topology{}, ErrDenied
	}
	return buildTopology(lists, access.UID, kind, name, uid)
}

func (n topologyItem) controlledBy(parent TopologyNode) bool {
	ownerKind, ownerName, ok := strings.Cut(n.owner, "/")
	if !ok || ownerName != parent.Name || strings.ToLower(ownerKind)+"s" != parent.Kind {
		return false
	}
	switch n.Kind {
	case "replicasets":
		return ownerKind == "Deployment"
	case "jobs":
		return ownerKind == "CronJob"
	case "pods":
		return ownerKind == "ReplicaSet" || ownerKind == "StatefulSet" || ownerKind == "DaemonSet" || ownerKind == "Job"
	}
	return false
}

func buildTopology(lists [][]topologyItem, nsUID uuid.UUID, kind, name string, uid uuid.UUID) (Topology, error) {
	byUID := make(map[uuid.UUID]TopologyNode)
	children := make(map[uuid.UUID][]uuid.UUID)
	for _, items := range lists {
		slices.SortFunc(items, func(a, b topologyItem) int { return strings.Compare(a.Name, b.Name) })
		for i, item := range items {
			if _, exists := byUID[item.UID]; exists || i > 0 && items[i-1].Name == item.Name {
				return Topology{}, ErrChanged
			}
			if parent, ok := byUID[item.OwnerUID]; ok && item.controlledBy(parent) {
				children[parent.UID] = append(children[parent.UID], item.UID)
			} else {
				item.OwnerUID = uuid.Nil
			}
			byUID[item.UID] = item.TopologyNode
		}
	}
	focus := byUID[uid]
	if focus.Kind != kind || focus.Name != name {
		return Topology{}, ErrChanged
	}
	// Include ancestors, but don't attribute a sibling's observation to the focus.
	nodes := []TopologyNode{focus}
	for p := focus.OwnerUID; p != uuid.Nil; p = byUID[p].OwnerUID {
		nodes = append(nodes, byUID[p])
	}
	slices.Reverse(nodes)
	containers := 0
	for i := len(nodes) - 1; i < len(nodes); i++ {
		containers += len(nodes[i].Containers)
		if len(nodes)+len(children[nodes[i].UID]) > 2500 || containers > 10000 {
			return Topology{}, ErrLimit
		}
		for _, child := range children[nodes[i].UID] {
			nodes = append(nodes, byUID[child])
		}
	}
	return Topology{NamespaceUID: nsUID, Nodes: nodes, Applications: []TopologyApplication{}}, nil
}
