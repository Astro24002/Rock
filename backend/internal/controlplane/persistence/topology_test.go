package persistence

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/delivery"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/team"
	"rock/internal/controlplane/telemetry"
)

func TestTelemetryBindingTopology(t *testing.T) {
	ctx := t.Context()
	db := newTestDB(t)
	now := time.Now().UTC().Add(-time.Second)
	tid := seedTeam(t, db, "ops", team.TeamStatusActive).ID
	user := seedUser(t, db, identity.UserStatusActive, "topology@example.org")
	member := seedMembership(t, db, user.ID, tid, team.RoleViewer, team.MembershipStatusActive, now, nil)
	b := delivery.Binding{ID: uuid.New(), TeamID: uuid.MustParse(tid), ApplicationID: uuid.New(), EnvironmentID: uuid.New(),
		Version: 1, ClusterUID: uuid.New(), Namespace: "test"}
	key := AppVersionKey{b.TeamID, b.ApplicationID, 1}
	api, store := uuid.New(), uuid.New()
	insert := func(row any) {
		t.Helper()
		require.NoError(t, db.Create(row).Error)
	}
	insert(&b)
	insert(&appRow{ID: b.ApplicationID, TeamID: b.TeamID, Version: 2, Slug: "demo"})
	insert(&appVersionRow{AppVersionKey: key, Name: "Example"})
	insert(&delivery.Config{TeamID: b.TeamID, BindingID: b.ID, Version: 1, AppVersion: 1})
	insert(&delivery.Config{TeamID: b.TeamID, BindingID: b.ID, Version: 2, AppVersion: 2})
	insert(&componentRow{key, api, "api", uuid.New(), 1, 8080})
	insert(&componentRow{key, store, "store", uuid.New(), 1, 5432})
	insert(&dependencyRow{key, api, store})
	claim := delivery.Claim{TeamID: b.TeamID, BindingID: b.ID, ComponentID: api, ClusterUID: b.ClusterUID, Namespace: b.Namespace, Name: "demo-api", Kind: "Deployment"}
	insert(&claim)
	claim.Kind = "Service"
	insert(&claim)
	claim.Name = "demo-old"
	insert(&claim)
	claim.Name, claim.ComponentID, claim.BindingID = "demo-store", store, uuid.New()
	insert(&claim)
	claim.BindingID, claim.Namespace = b.ID, "foreign"
	insert(&claim)

	repo := NewRepository(db)
	want := Topology{Status: telemetry.StatusOK, Components: []TopologyComponent{
		{ID: store, Name: "store", DependsOn: []uuid.UUID{}, Resources: []TopologyResource{}},
		{ID: api, Name: "api", DependsOn: []uuid.UUID{store}, Resources: []TopologyResource{
			{Kind: "Deployment", Name: "demo-api"}, {Kind: "Service", Name: "demo-api"},
		}},
	}}
	require.Equal(t, want, repo.bindingTopology(ctx, b, now))

	// Version 2 has been staged since generation 2 rolled out version 1.
	b.Generation, b.Version = 2, 2
	require.NoError(t, db.Save(&b).Error)
	release := releaseRow{TeamID: b.TeamID, ID: uuid.New(), ApplicationID: b.ApplicationID, ApplicationVersion: 1, Revision: 1}
	insert(&release)
	d := delivery.Deployment{TeamID: b.TeamID, ID: uuid.New(), BindingID: b.ID, Generation: 2, ConfigVersion: 1, ReleaseID: release.ID,
		Status: "succeeded", CreatedAt: now.Add(-time.Hour), UpdatedAt: now.Add(-time.Hour)}
	insert(&d)
	insert(&runtimeRow{TeamID: b.TeamID, BindingID: b.ID, Generation: 1, Sample: []byte(`invalid`)})
	pod := delivery.Instance{UID: uuid.New(), Name: "demo-api-1", Node: "canary"}
	state := delivery.RuntimeState{Health: "healthy", Components: []delivery.RuntimeComponent{{Name: "demo-api", Image: "canary", Instances: []delivery.Instance{pod}}}}
	require.NoError(t, repo.saveObservation(ctx, d, now, state))
	require.Equal(t, want, repo.bindingTopology(ctx, b, now.Add(90*time.Second)))
	want.Components[1].Resources = append(want.Components[1].Resources, TopologyResource{Kind: "Pod", Name: pod.Name, UID: pod.UID.String()})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The sampled call runs opposite to the declaration.
		const span = `{"spanID":"%016x","traceID":"123456789abcdef0","duration":4200,"startTime":%d,"tags":[
			{"key":"team_id","value":%q},{"key":"application_id","value":%q},{"key":"environment_id","value":%q},
			{"key":"rock_component_id","value":%q}],"references":[%s]}`
		fmt.Fprint(w, `{"data":[{"traceID":"123456789abcdef0","spans":[`)
		fmt.Fprintf(w, span, 1, now.UnixMicro(), b.TeamID, b.ApplicationID, b.EnvironmentID, store, "")
		fmt.Fprint(w, ",")
		fmt.Fprintf(w, span, 2, now.UnixMicro(), b.TeamID, b.ApplicationID, b.EnvironmentID, api, `{"refType":"CHILD_OF","traceID":"123456789abcdef0","spanID":"0000000000000001"}`)
		fmt.Fprint(w, `]}]}`)
	}))
	defer server.Close()
	client, err := telemetry.New("", "", "", server.URL)
	require.NoError(t, err)
	s := TelemetryStore{Repository: repo, Source: client}
	req := TelemetryRequest{TeamID: b.TeamID, BindingID: b.ID, ActorID: uuid.MustParse(user.ID), MembershipID: uuid.MustParse(member.ID), Minutes: 15}
	window, err := s.QueryTelemetry(ctx, req)
	require.NoError(t, err)
	require.Empty(t, window.Deployments)
	require.Equal(t, want, window.Topology)
	require.Equal(t, telemetry.StatusOK, window.Traces.Status)
	require.Len(t, window.Traces.Calls, 1)
	require.Equal(t, store, window.Traces.Calls[0].From)
	require.Equal(t, api, window.Traces.Calls[0].To)
	data, err := json.Marshal(window)
	require.NoError(t, err)
	require.NotContains(t, string(data), "canary")
	for _, part := range []string{`"topology":{"status":"ok"`, `"depends_on":[]`, `"resources":[]`, `"traces":{"status":"ok"`, `"duration_ms":4.2`} {
		require.Contains(t, string(data), part)
	}
	// A mismatched release must not select declarations from a newer version.
	require.NoError(t, db.Model(&release).Update("application_version", 2).Error)
	window, err = s.QueryTelemetry(ctx, req)
	require.NoError(t, err)
	require.Equal(t, Topology{Status: telemetry.StatusUnavailable, Components: []TopologyComponent{}}, window.Topology)
	require.Equal(t, telemetry.Traces{Status: telemetry.StatusUnavailable, Calls: []telemetry.Call{}}, window.Traces)
}
