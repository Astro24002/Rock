package persistence

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"rock/internal/controlplane/delivery"
	"rock/internal/controlplane/resources"
)

// Only the observer records live Pod UIDs. Claims reserve names, and a frozen
// plan can contain pre-deployment UIDs, so neither proves current ownership.
func (s *ProjectCIStore) LinkResourceApplications(ctx context.Context, team uuid.UUID, ns string, graph *resources.Topology) error {
	graph.Applications = []resources.TopologyApplication{}
	pods := make(map[uuid.UUID]string)
	for _, n := range graph.Nodes {
		if n.Kind == "pods" && n.UID != uuid.Nil && n.Name != "" {
			pods[n.UID] = n.Name
		}
	}
	if len(pods) == 0 {
		return nil
	}

	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	const maxSamples = 2500
	rows, err := s.db.WithContext(ctx).Table("application_bindings b").
		Select("a.id,a.name,b.id,v.id,v.revision,o.sample").
		Joins("JOIN applications a ON a.team_id=b.team_id AND a.id=b.application_id").
		Joins("JOIN deployments d ON d.team_id=b.team_id AND d.binding_id=b.id AND d.generation=b.generation").
		Joins("JOIN releases v ON v.team_id=d.team_id AND v.id=d.release_id AND v.application_id=a.id").
		Joins("JOIN runtime_observations o ON o.team_id=d.team_id AND o.binding_id=d.binding_id AND o.generation=d.generation").
		Where("b.team_id=? AND b.namespace=? AND b.namespace_uid=? AND b.generation>0", team, ns, graph.NamespaceUID).
		Order("a.name,b.id").Limit(maxSamples + 1).Rows()
	if err != nil {
		return err
	}
	defer rows.Close()
	links := []resources.TopologyApplication{}
	remaining := 16 << 20
	for count := 0; rows.Next(); count++ {
		var link resources.TopologyApplication
		var sample []byte
		if err := rows.Scan(&link.ApplicationID, &link.Application, &link.BindingID, &link.ReleaseID, &link.Version, &sample); err != nil {
			return err
		}
		remaining -= len(sample)
		if count >= maxSamples || remaining < 0 {
			return resources.ErrLimit
		}
		var state delivery.RuntimeState
		if err := json.Unmarshal(sample, &state); err != nil {
			return err
		}
		// A failed poll retains the previous instances, even on authority loss.
		if state.LastSuccess == nil || state.At(time.Now().UTC()).Error != "" {
			continue
		}
		for _, component := range state.Components {
			for _, instance := range component.Instances {
				if name, ok := pods[instance.UID]; ok && name == instance.Name {
					link.Component = component.Name
					links = append(links, link)
					break
				}
			}
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	graph.Applications = links
	return nil
}
