package persistence

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/delivery"
	"rock/internal/controlplane/resources"
)

func TestLinkResourceApplications(t *testing.T) {
	ctx := t.Context()
	db := newTestDB(t)
	store := NewProjectCIStore(NewRepository(db), nil)
	b := delivery.Binding{ID: uuid.New(), TeamID: uuid.New(), ApplicationID: uuid.New(), EnvironmentID: uuid.New(),
		Namespace: "dev", NamespaceUID: uuid.New(), Generation: 2, Version: 5}
	app := appRow{TeamID: b.TeamID, ID: b.ApplicationID, Name: "Example", Slug: "demo", Version: 4}
	release := releaseRow{TeamID: b.TeamID, ApplicationID: app.ID, ID: uuid.New(), Revision: 7, ApplicationVersion: 3}
	d := delivery.Deployment{TeamID: b.TeamID, ID: uuid.New(), BindingID: b.ID, Generation: b.Generation,
		ConfigVersion: 4, ReleaseID: release.ID, Status: "succeeded"}
	for _, row := range []any{&app, &b, &release, &d} {
		require.NoError(t, db.Create(row).Error)
	}
	pod := resources.TopologyNode{UID: uuid.New(), Kind: "pods", Name: "demo-api-1"}
	second := resources.TopologyNode{UID: uuid.New(), Kind: "pods", Name: "demo-api-2"}
	dep := resources.TopologyNode{UID: uuid.New(), Kind: "deployments", Name: "demo-api"}
	sample := delivery.RuntimeState{Health: "healthy", Components: []delivery.RuntimeComponent{
		{Name: dep.Name, Image: "private-image", Instances: []delivery.Instance{
			{UID: pod.UID, Name: pod.Name, Node: "private-node"}, {UID: second.UID, Name: second.Name}}},
		{Name: "demo-other", Instances: []delivery.Instance{{UID: uuid.New(), Name: pod.Name}}},
	}}
	graph := resources.Topology{NamespaceUID: b.NamespaceUID, Nodes: []resources.TopologyNode{dep, pod, second}}
	link := resources.TopologyApplication{ApplicationID: app.ID, Application: app.Name, BindingID: b.ID,
		ReleaseID: release.ID, Version: release.Revision, Component: dep.Name}
	check := func(t *testing.T, team uuid.UUID, ns string, graph resources.Topology, match bool) {
		t.Helper()
		graph.Applications = []resources.TopologyApplication{{Application: "old"}}
		require.NoError(t, store.LinkResourceApplications(ctx, team, ns, &graph))
		if !match {
			require.Equal(t, []resources.TopologyApplication{}, graph.Applications)
			return
		}
		require.Equal(t, []resources.TopologyApplication{link}, graph.Applications)
		raw, err := json.Marshal(graph)
		require.NoError(t, err)
		require.NotContains(t, string(raw), "private")
	}
	now := time.Now().UTC().Add(-5 * time.Second)
	check(t, b.TeamID, b.Namespace, graph, false)
	require.NoError(t, store.saveObservation(ctx, d, now.Add(-2*time.Minute), sample))
	check(t, b.TeamID, b.Namespace, graph, false)
	require.NoError(t, store.saveObservation(ctx, d, now, sample))
	check(t, b.TeamID, b.Namespace, graph, true)
	check(t, uuid.New(), b.Namespace, graph, false)
	check(t, b.TeamID, "prod", graph, false)
	check(t, b.TeamID, b.Namespace, resources.Topology{NamespaceUID: uuid.New(), Nodes: graph.Nodes}, false)
	for _, n := range []resources.TopologyNode{
		dep, {UID: uuid.New(), Name: pod.Name, Kind: "pods"}, {UID: pod.UID, Name: pod.Name, Kind: "jobs"},
		{UID: pod.UID, Name: "another", Kind: "pods"},
	} {
		check(t, b.TeamID, b.Namespace, resources.Topology{NamespaceUID: b.NamespaceUID, Nodes: []resources.TopologyNode{n}}, false)
	}
	// The failed poll retained the matching UIDs, but is no longer trustworthy.
	require.NoError(t, store.saveObservation(ctx, d, now.Add(time.Second), delivery.RuntimeState{Error: "AUTHORITY_CHANGED"}))
	check(t, b.TeamID, b.Namespace, graph, false)
	require.NoError(t, store.saveObservation(ctx, d, now.Add(2*time.Second), sample))
	check(t, b.TeamID, b.Namespace, graph, true)
	// Even with a deployment for the new generation, the old sample must not join.
	b.Generation++
	require.NoError(t, db.Save(&b).Error)
	d.ID, d.Generation = uuid.New(), b.Generation
	require.NoError(t, db.Create(&d).Error)
	check(t, b.TeamID, b.Namespace, graph, false)
}
