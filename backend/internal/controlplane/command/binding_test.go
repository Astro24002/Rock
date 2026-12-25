package command

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/application"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/delivery"
	"rock/internal/controlplane/persistence"
)

func TestBindingOwnershipAndConfigVersions(t *testing.T) {
	ctx, f := context.Background(), newEnvironmentFixture(t)
	vault := credentialTestVault(t)
	f.service.WithCredentialVault(vault)
	store := persistence.NewProjectCIStore(f.repo, vault)
	_, err := f.service.CreateProject(ctx, f.owner, "project", CreateProject{TeamID: f.teamID, Slug: "api", RepositoryURL: "https://example.com/org/api.git"})
	require.NoError(t, err)
	projects, err := f.repo.ListProjects(ctx, f.teamID)
	require.NoError(t, err)
	app, err := f.service.SaveApplication(ctx, f.owner, "app", SaveApplication{TeamID: f.teamID, Slug: "portal", Name: "Portal", Components: []application.Component{{ID: uuid.New(), Key: "api", ProjectID: projects[0].ID, Template: application.Template{Version: 1, Port: 8080}}}})
	require.NoError(t, err)
	namespaces := map[string]uuid.UUID{"kube-system": uuid.New(), "sandbox": uuid.New()}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for name, id := range namespaces {
			if r.Method == "GET" && r.URL.Path == "/api/v1/namespaces/"+name && r.Header.Get("Authorization") == "Bearer binding-token" {
				fmt.Fprintf(w, `{"metadata":{"name":%q,"uid":%q},"status":{"phase":"Active"}}`, name, id.String())
				return
			}
		}
		t.Error("unexpected API call", r.Method, r.URL.Path)
		w.WriteHeader(403)
	}))
	defer server.Close()
	ca := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))
	setup := func(name, level string) ConfigureBinding {
		t.Helper()
		require.NoError(t, store.WriteEnvironment(ctx, f.teamID, uuid.Nil, name, level, "", false))
		envs, _, err := store.DeliveryCatalogue(ctx, f.teamID)
		require.NoError(t, err)
		for _, env := range envs {
			if env.Name != name {
				continue
			}
			target := credential.DeploymentTarget{Name: name, Kind: "kubernetes", EnvironmentID: env.ID, KubeConfig: credential.KubeConfig{Endpoint: server.URL, Namespace: "sandbox", CAPEM: ca}}
			require.NoError(t, store.WriteTarget(ctx, f.teamID, uuid.Nil, target, "binding-token"))
			var targets []credential.DeploymentTarget
			require.NoError(t, f.db.Where("team_id=?", f.teamID).Find(&targets).Error)
			for _, item := range targets {
				if item.Name == name {
					return ConfigureBinding{TeamID: f.teamID, Setup: delivery.Setup{ApplicationID: app.ID, AppVersion: 1, EnvironmentID: uuid.MustParse(env.ID), TargetID: uuid.MustParse(item.ID), TargetVersion: item.Version, Resources: delivery.Resources{Replicas: 2, CPUMilli: 250, MemoryMi: 512}}}
				}
			}
		}
		t.Fatal("missing target")
		return ConfigureBinding{}
	}
	in := setup("qa", "test")
	// Pre-R5 targets remain historical data; a stored team token cannot authorize a read.
	_, err = store.TargetIdentity(ctx, f.teamID, in.Setup)
	require.ErrorIs(t, err, delivery.ErrConflict)
	identity := delivery.Identity{ClusterUID: namespaces["kube-system"], NamespaceUID: namespaces["sandbox"], Namespace: "sandbox"}
	_, err = store.TargetIdentity(ctx, uuid.New(), in.Setup)
	require.Error(t, err)
	_, err = f.service.ConfigureBinding(ctx, f.owner, "developer", in, identity)
	require.Error(t, err)
	op, err := f.service.ConfigureBinding(ctx, f.admin, "bind", in, identity)
	require.NoError(t, err)
	replay, err := f.service.ConfigureBinding(ctx, f.admin, "bind", in, delivery.Identity{})
	require.NoError(t, err)
	require.Equal(t, op.ID, replay.ID)
	alias := setup("duplicate", "development")
	_, err = f.service.ConfigureBinding(ctx, f.admin, "alias", alias, identity)
	require.ErrorIs(t, err, delivery.ErrConflict)
	for _, level := range []string{"production", "unknown"} {
		protected := setup(level, level)
		_, err = f.service.ConfigureBinding(ctx, f.admin, level, protected, identity)
		require.ErrorIs(t, err, delivery.ErrProtected)
		if level == "production" {
			require.ErrorIs(t, store.WriteEnvironment(ctx, f.teamID, protected.EnvironmentID, level, "test", "normal", false), credential.ErrDeploymentConflict)
		}
	}
	in.BindingID = op.ID
	in.ExpectedVersion = 1
	in.Replicas = 3
	replaced := identity
	replaced.NamespaceUID = uuid.New()
	_, err = f.service.ConfigureBinding(ctx, f.admin, "replaced", in, replaced)
	require.ErrorIs(t, err, delivery.ErrConflict)
	_, err = f.service.ConfigureBinding(ctx, f.admin, "v2", in, identity)
	require.NoError(t, err)
	_, err = f.service.ConfigureBinding(ctx, f.admin, "stale", in, identity)
	require.ErrorIs(t, err, delivery.ErrConflict)
	items, err := f.repo.ListBindings(ctx, f.teamID, app.ID)
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Equal(t, 2, items[0].Version)
	require.Equal(t, 3, items[0].Config.Replicas)
	data, err := json.Marshal(items)
	require.NoError(t, err)
	require.NotContains(t, string(data), "binding-token")
	require.NotContains(t, string(data), server.URL)
	var versions []delivery.Config
	require.NoError(t, f.db.Order("version").Find(&versions).Error)
	require.Len(t, versions, 2)
	require.Equal(t, 2, versions[0].Replicas)
	require.NotEqual(t, versions[0].ContentHash, versions[1].ContentHash)
}
