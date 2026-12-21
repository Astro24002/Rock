package persistence

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"rock/internal/controlplane/delivery"
	"rock/internal/controlplane/telemetry"
)

type Topology struct {
	Status     string              `json:"status"`
	Components []TopologyComponent `json:"components"`
}

type TopologyComponent struct {
	ID        uuid.UUID          `json:"id"`
	Name      string             `json:"name"`
	Resources []TopologyResource `json:"resources"`
	DependsOn []uuid.UUID        `json:"depends_on"`
}

type TopologyResource struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
	UID  string `json:"uid"`
}

func (r *Repository) bindingTopology(ctx context.Context, b delivery.Binding, now time.Time) Topology {
	empty := Topology{Status: telemetry.StatusUnavailable, Components: []TopologyComponent{}}
	db := r.db.WithContext(ctx)
	// A new config may be staged but not deployed. Pin declarations and pods
	// to the same generation, even if its rollout predates the query window.
	var snapshot struct {
		AppVersion int
		Sample     []byte
	}
	q := db.Table("environment_config_versions c").Where("c.team_id=? AND c.binding_id=?", b.TeamID, b.ID)
	if b.Generation == 0 {
		q = q.Select("c.app_version").Where("c.version=?", b.Version)
	} else {
		q = q.Select("c.app_version,o.sample").
			Joins("JOIN deployments d ON d.team_id=c.team_id AND d.binding_id=c.binding_id AND d.config_version=c.version").
			Joins("JOIN releases v ON v.team_id=d.team_id AND v.id=d.release_id AND v.application_id=? AND v.application_version=c.app_version", b.ApplicationID).
			Joins("LEFT JOIN runtime_observations o ON o.team_id=d.team_id AND o.binding_id=d.binding_id AND o.generation=d.generation").
			Where("d.generation=?", b.Generation)
	}
	res := q.Scan(&snapshot)
	if res.Error != nil || snapshot.AppVersion < 1 {
		if res.Error == nil && res.RowsAffected == 0 && b.Generation == 0 {
			empty.Status = telemetry.StatusNoSamples
		}
		return empty
	}
	app, err := r.FindApplication(ctx, b.TeamID, b.ApplicationID, snapshot.AppVersion)
	if err != nil {
		return empty
	}
	components := make([]TopologyComponent, len(app.Components))
	byName := make(map[string]*TopologyComponent, len(components))
	names := make([]string, len(components))
	for i, c := range app.Components {
		components[i] = TopologyComponent{ID: c.ID, Name: c.Key, Resources: []TopologyResource{}, DependsOn: c.DependsOn}
		names[i] = app.Slug + "-" + c.Key
		byName[names[i]] = &components[i]
	}
	// Claims reserve names, not UIDs. Old claims can outlive a component rename.
	var claims []delivery.Claim
	if db.Where("team_id=? AND binding_id=? AND cluster_uid=? AND namespace=?", b.TeamID, b.ID, b.ClusterUID, b.Namespace).
		Where("kind IN ('Deployment','Service') AND name IN ?", names).Order("kind,name").Find(&claims).Error != nil {
		return empty
	}
	for _, claim := range claims {
		c := byName[claim.Name]
		if c == nil || c.ID != claim.ComponentID {
			return empty
		}
		c.Resources = append(c.Resources, TopologyResource{Kind: claim.Kind, Name: claim.Name})
	}
	var state delivery.RuntimeState
	if len(snapshot.Sample) != 0 && json.Unmarshal(snapshot.Sample, &state) != nil {
		return empty
	}
	// Failed observations retain old instances. Do not report them as current.
	if state.LastSuccess != nil && state.At(now).Error == "" {
		for _, observed := range state.Components {
			c := byName[observed.Name]
			if c == nil {
				return empty
			}
			for _, pod := range observed.Instances {
				if pod.UID == uuid.Nil || pod.Name == "" {
					return empty
				}
				c.Resources = append(c.Resources, TopologyResource{Kind: "Pod", Name: pod.Name, UID: pod.UID.String()})
			}
		}
	}
	return Topology{Status: telemetry.StatusOK, Components: components}
}
