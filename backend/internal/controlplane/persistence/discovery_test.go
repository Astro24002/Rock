package persistence

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/delivery"
	"rock/internal/controlplane/identity"
	"rock/internal/controlplane/team"
)

type discoveryFixture struct {
	*ProjectCIStore
	actor                        delivery.DiscoveryActor
	target                       credential.DeploymentTarget
	app, cluster, namespace, uid uuid.UUID
	mu                           sync.Mutex
	calls                        int
	list                         string
	onList                       func()
}

func (f *discoveryFixture) callsMade() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func (f *discoveryFixture) change(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
}

func (f *discoveryFixture) admin(t *testing.T, slug string) delivery.DiscoveryActor {
	u := seedUser(t, f.db, identity.UserStatusActive, slug+"@example.org")
	g := seedTeam(t, f.db, slug, team.TeamStatusActive)
	m := seedMembership(t, f.db, u.ID, g.ID, team.Roles(team.RoleAdmin, team.RoleRelease), team.MembershipStatusActive, time.Now().Add(-time.Hour), nil)
	return delivery.DiscoveryActor{TeamID: uuid.MustParse(g.ID), UserID: uuid.MustParse(u.ID), MembershipID: uuid.MustParse(m.ID)}
}

func newDiscoveryFixture(t *testing.T) *discoveryFixture {
	t.Helper()
	v, err := credential.NewVault(credential.Keyring{ActiveKeyID: "test", Keys: map[string][]byte{"test": bytes.Repeat([]byte{1}, 32)}, IdempotencyKey: bytes.Repeat([]byte{2}, 32)})
	require.NoError(t, err)
	return setupDiscovery(t, NewRepository(newTestDB(t)), v)
}

func setupDiscovery(t *testing.T, repo *Repository, v *credential.Vault) *discoveryFixture {
	t.Helper()
	f := &discoveryFixture{ProjectCIStore: NewProjectCIStore(repo, v), app: uuid.New(), cluster: uuid.New(), namespace: uuid.New(), uid: uuid.New()}
	f.connection = fixtureConnection(v)
	f.actor = f.admin(t, "discovery-"+uuid.NewString())
	require.NoError(t, f.db.Create(&appRow{ID: f.app, TeamID: f.actor.TeamID, Slug: "app", Version: 1}).Error)
	f.list = fmt.Sprintf(`{"apiVersion":"apps/v1","kind":"DeploymentList","metadata":{"continue":"hidden-cursor"},"items":[{
		"metadata":{"uid":%q,"namespace":"qa","name":"api.v2","resourceVersion":"1","labels":{"app.kubernetes.io/managed-by":"Helm"},"annotations":{"note":"hidden-note"}},
		"spec":{"replicas":2,"template":{"spec":{"initContainers":[{"image":"busybox:1"}],"containers":[{"image":"repo/app:v1","env":[{"value":"hidden-password"}]},{"image":"user:hidden-auth@example.org/app"}]}}},
		"status":{"availableReplicas":2}}]}`, f.uid.String())
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.calls++
		if r.Method != "GET" || r.Header.Get("Authorization") != "Bearer hidden-token" || r.ContentLength != 0 {
			t.Error("unexpected request")
			w.WriteHeader(403)
			return
		}
		switch r.RequestURI {
		case "/api/v1/namespaces/kube-system", "/api/v1/namespaces/qa":
			name := strings.TrimPrefix(r.URL.Path, "/api/v1/namespaces/")
			id := f.cluster
			if name == "qa" {
				id = f.namespace
			}
			fmt.Fprintf(w, `{"metadata":{"name":%q,"uid":%q},"status":{"phase":"Active"}}`, name, id.String())
		case "/apis/apps/v1/namespaces/qa/deployments?limit=50":
			if f.onList != nil {
				f.onList()
			}
			fmt.Fprint(w, f.list)
		default:
			t.Errorf("unexpected path %s", r.RequestURI)
			w.WriteHeader(403)
		}
	}))
	t.Cleanup(srv.Close)
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	ctx := context.Background()
	require.NoError(t, f.WriteEnvironment(ctx, f.actor.TeamID, uuid.Nil, "qa", "test", "normal", false))
	envs, _, err := f.DeliveryCatalogue(ctx, f.actor.TeamID)
	require.NoError(t, err)
	target := credential.DeploymentTarget{Kind: "kubernetes", Name: "qa", EnvironmentID: envs[0].ID, KubeConfig: credential.KubeConfig{Endpoint: srv.URL, Namespace: "qa", CAPEM: string(ca)}}
	require.NoError(t, f.WriteTarget(ctx, f.actor.TeamID, uuid.Nil, target, "hidden-token"))
	var targets []credential.DeploymentTarget
	err = repo.db.Where("team_id=?", f.actor.TeamID).Find(&targets).Error
	require.NoError(t, err)
	f.target = targets[0]
	return f
}

func (f *discoveryFixture) preview(t *testing.T) delivery.DiscoveryRequest {
	t.Helper()
	p, err := f.PreviewDiscovery(context.Background(), f.actor, uuid.MustParse(f.target.ID))
	require.NoError(t, err)
	require.Equal(t, f.cluster, p.ClusterUID)
	require.Equal(t, f.namespace, p.NamespaceUID)
	require.True(t, p.Truncated && p.ReadOnly)
	require.Len(t, p.Deployments, 1)
	d := p.Deployments[0]
	require.Equal(t, "helm", d.Manager)
	require.Equal(t, []string{"busybox:1", "repo/app:v1", "unknown"}, d.Images)
	require.Equal(t, f.uid, d.UID)
	require.Len(t, d.ConfigDigest, 71)
	b, err := json.Marshal(p)
	require.NoError(t, err)
	require.NotContains(t, string(b), "hidden-")
	return delivery.DiscoveryRequest{ApplicationID: f.app, TargetID: p.TargetID, TargetVersion: p.TargetVersion, ReadOnly: true, UID: d.UID, Name: d.Name, PreviewHash: d.PreviewHash}
}

func TestDiscoveryLifecycle(t *testing.T) {
	f := newDiscoveryFixture(t)
	ctx := context.Background()
	in := f.preview(t)
	other := f.admin(t, "other")
	_, err := f.PreviewDiscovery(ctx, other, in.TargetID)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	foreign := in
	foreign.ApplicationID = uuid.New()
	require.NoError(t, f.db.Create(&appRow{ID: foreign.ApplicationID, TeamID: other.TeamID, Slug: "foreign"}).Error)
	_, err = f.ImportDiscovery(ctx, f.actor, "test", foreign)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	require.Equal(t, 3, f.callsMade())
	f.change(func() { f.list = strings.Replace(f.list, `"resourceVersion":"1"`, `"resourceVersion":"2"`, 1) })
	item, err := f.ImportDiscovery(ctx, f.actor, "test", in)
	require.NoError(t, err)
	require.Equal(t, 6, f.callsMade())
	require.True(t, item.ReadOnly)
	require.Equal(t, f.actor.UserID, item.CreatedBy)
	require.Equal(t, f.uid, item.UID)
	items, err := f.ListDiscoveryImports(ctx, f.actor)
	require.NoError(t, err)
	require.Equal(t, []delivery.DiscoveryImport{item}, items)
	b, err := json.Marshal(items)
	require.NoError(t, err)
	for _, hidden := range []string{"hidden-", "preview_hash", "status", "endpoint", "ca_pem"} {
		require.NotContains(t, string(b), hidden)
	}
	items, err = f.ListDiscoveryImports(ctx, other)
	require.NoError(t, err)
	require.Empty(t, items)
	require.ErrorIs(t, f.RemoveDiscoveryImport(ctx, other, "delete", item.ID), gorm.ErrRecordNotFound)
	_, err = f.ImportDiscovery(ctx, f.actor, "test", foreign)
	require.ErrorIs(t, err, delivery.ErrConflict)
	require.ErrorIs(t, f.RemoveDiscoveryImport(ctx, f.actor, "test", item.ID), delivery.ErrConflict)
	require.ErrorIs(t, f.DeleteTarget(ctx, f.actor.TeamID, in.TargetID), credential.ErrDeploymentConflict)
	moved := f.target
	moved.Namespace = "other"
	require.ErrorIs(t, f.WriteTarget(ctx, f.actor.TeamID, in.TargetID, moved, ""), credential.ErrDeploymentConflict)
	for range 2 {
		require.NoError(t, f.RemoveDiscoveryImport(ctx, f.actor, "delete", item.ID))
	}
	_, err = f.ImportDiscovery(ctx, f.actor, "test", in)
	require.ErrorIs(t, err, delivery.ErrConflict)
	require.Equal(t, 6, f.callsMade())
	require.NoError(t, f.DeleteTarget(ctx, f.actor.TeamID, in.TargetID))
	for _, table := range []string{"discovery_imports", "binding_claims", "application_bindings", "application_versions", "deployments", "releases", "runtime_observations"} {
		var n int64
		require.NoError(t, f.db.Table(table).Count(&n).Error)
		require.Zero(t, n, table)
	}
}

func TestDiscoveryRevalidation(t *testing.T) {
	f := newDiscoveryFixture(t)
	ctx := context.Background()
	in := f.preview(t)
	original := f.list
	for _, old := range []string{"hidden-password", "repo/app:v1", "Helm", "hidden-note", f.uid.String()} {
		f.change(func() { f.list = strings.Replace(original, old, uuid.NewString(), 1) })
		_, err := f.ImportDiscovery(ctx, f.actor, "test", in)
		require.ErrorIs(t, err, delivery.ErrConflict, old)
	}
	f.change(func() { f.list = original })
	for _, id := range []*uuid.UUID{&f.cluster, &f.namespace} {
		old := *id
		f.change(func() { *id = uuid.New() })
		_, err := f.ImportDiscovery(ctx, f.actor, "test", in)
		require.ErrorIs(t, err, delivery.ErrConflict)
		f.change(func() { *id = old })
	}
	var updateErr error
	f.change(func() {
		f.onList = func() { updateErr = f.WriteTarget(ctx, f.actor.TeamID, in.TargetID, f.target, "hidden-token") }
	})
	_, err := f.ImportDiscovery(ctx, f.actor, "test", in)
	f.change(func() { f.onList = nil })
	require.NoError(t, updateErr)
	require.ErrorIs(t, err, delivery.ErrConflict)
	calls := f.callsMade()
	_, err = f.ImportDiscovery(ctx, f.actor, "test", in)
	require.ErrorIs(t, err, delivery.ErrConflict)
	require.Equal(t, calls, f.callsMade())
	in.TargetVersion++
	_, err = f.ImportDiscovery(ctx, f.actor, "test", in)
	require.ErrorIs(t, err, delivery.ErrConflict)
	in = f.preview(t)
	f.change(func() {
		f.onList = func() {
			updateErr = f.db.Model(&membershipRow{}).Where("id=?", f.actor.MembershipID).Update("role", "developer").Error
		}
	})
	_, err = f.ImportDiscovery(ctx, f.actor, "test", in)
	f.change(func() { f.onList = nil })
	require.NoError(t, updateErr)
	require.ErrorIs(t, err, delivery.ErrProtected)
	calls = f.callsMade()
	_, err = f.PreviewDiscovery(ctx, f.actor, in.TargetID)
	require.ErrorIs(t, err, delivery.ErrProtected)
	_, err = f.ListDiscoveryImports(ctx, f.actor)
	require.ErrorIs(t, err, delivery.ErrProtected)
	require.Equal(t, calls, f.callsMade())
	var count int64
	require.NoError(t, f.db.Model(&delivery.DiscoveryImport{}).Count(&count).Error)
	require.Zero(t, count)
}

func TestDiscoveryConcurrentImport(t *testing.T) {
	f := newDiscoveryFixture(t)
	// SQLite lacks FOR UPDATE. Keep concurrent callers but serialize DB writes here;
	// TestDiscoveryMariaDB runs the same scenario with concurrent transactions.
	db, err := f.db.DB()
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	exerciseConcurrentDiscovery(t, f)
}

func TestDiscoveryReplayAfterRollback(t *testing.T) {
	f := newDiscoveryFixture(t)
	in := f.preview(t)
	committed, err := f.ImportDiscovery(context.Background(), f.actor, "same-key", in)
	require.NoError(t, err)

	receipt := discoveryReceipt{TeamID: f.actor.TeamID, ActorID: f.actor.UserID,
		KeyHash: delivery.Hash("same-key"), Action: "import", RequestHash: delivery.Hash(in)}
	// The competing transaction allocated its own ID before its insert rolled back.
	result := delivery.DiscoveryImport{ID: uuid.New()}
	replayed, err := receipt.replay(f.db, &result)
	require.NoError(t, err)
	require.True(t, replayed)
	require.Equal(t, committed, result)
}

func TestDiscoveryOwnership(t *testing.T) {
	f := newDiscoveryFixture(t)
	ctx := context.Background()
	in := f.preview(t)
	original := f.list
	for label, manager := range map[string]string{
		`"argocd.argoproj.io/instance":"private"`:       "argocd",
		`"helm.toolkit.fluxcd.io/name":"private"`:       "flux",
		`"rock.dev/binding-id":"private"`:               "rock",
		`"app.kubernetes.io/managed-by":"private"`:      "unknown",
		`"rock.dev/team-id":"` + uuid.NewString() + `"`: "",
	} {
		f.change(func() { f.list = strings.Replace(original, `"app.kubernetes.io/managed-by":"Helm"`, label, 1) })
		p, err := f.PreviewDiscovery(ctx, f.actor, in.TargetID)
		require.NoError(t, err)
		if manager == "" {
			require.Empty(t, p.Deployments)
		} else {
			require.Len(t, p.Deployments, 1)
			require.Equal(t, manager, p.Deployments[0].Manager)
		}
		_, err = f.ImportDiscovery(ctx, f.actor, "changed-owner", in)
		require.ErrorIs(t, err, delivery.ErrConflict)
	}
}

func TestDiscoveryRejectsUnexpectedResponse(t *testing.T) {
	f := newDiscoveryFixture(t)
	original := f.list
	for _, bad := range []string{
		strings.Replace(original, `"namespace":"qa"`, `"namespace":"other"`, 1),
		strings.Replace(original, `"DeploymentList"`, `"SecretList"`, 1),
		strings.Replace(original, `"items":[`, `"items":[`+strings.Repeat(`{},`, 50), 1),
		strings.Replace(original, `"name":"api.v2"`, `"name":"../../secrets"`, 1),
		original + strings.Repeat(" ", 4<<20), original + `{}`,
	} {
		f.change(func() { f.list = bad })
		p, err := f.PreviewDiscovery(context.Background(), f.actor, uuid.MustParse(f.target.ID))
		require.ErrorIs(t, err, credential.ErrClusterUnavailable)
		require.Zero(t, p)
	}
}

func TestDiscoveryMariaDB(t *testing.T) {
	repo, v := drillDB(t)
	var version int
	require.NoError(t, repo.db.Raw("SELECT version FROM schema_migrations WHERE dirty=0").Scan(&version).Error)
	require.GreaterOrEqual(t, version, 49)
	exerciseConcurrentDiscovery(t, setupDiscovery(t, repo, v))
}

func exerciseConcurrentDiscovery(t *testing.T, f *discoveryFixture) {
	t.Helper()
	ctx := context.Background()
	in := f.preview(t)
	type response struct {
		item delivery.DiscoveryImport
		err  error
	}
	ch := make(chan response, 6)
	for range cap(ch) {
		go func() { item, err := f.ImportDiscovery(ctx, f.actor, "same-key", in); ch <- response{item, err} }()
	}
	var results []response
	for range cap(ch) {
		results = append(results, <-ch)
	}
	id := results[0].item.ID
	for _, r := range results {
		require.NoError(t, r.err)
		require.Equal(t, id, r.item.ID)
	}
	require.NotEqual(t, uuid.Nil, id)
	_, err := f.ImportDiscovery(ctx, f.actor, "other-key", in)
	require.ErrorIs(t, err, delivery.ErrConflict)
	items, err := f.ListDiscoveryImports(ctx, f.actor)
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Equal(t, id, items[0].ID)
	require.Equal(t, in.UID, items[0].UID)
	require.Equal(t, []string{"busybox:1", "repo/app:v1", "unknown"}, items[0].Images)
	require.ErrorIs(t, f.DeleteTarget(ctx, f.actor.TeamID, in.TargetID), credential.ErrDeploymentConflict)
	calls := f.callsMade()
	errs := make(chan error, 4)
	for range cap(errs) {
		go func() { errs <- f.RemoveDiscoveryImport(ctx, f.actor, "remove", id) }()
	}
	for range cap(errs) {
		require.NoError(t, <-errs)
	}
	items, err = f.ListDiscoveryImports(ctx, f.actor)
	require.NoError(t, err)
	require.Empty(t, items)
	_, err = f.ImportDiscovery(ctx, f.actor, "same-key", in)
	require.ErrorIs(t, err, delivery.ErrConflict)
	require.Equal(t, calls, f.callsMade())
	require.NoError(t, f.DeleteTarget(ctx, f.actor.TeamID, in.TargetID))
	var audit []discoveryReceipt
	require.NoError(t, f.db.Where("team_id=?", f.actor.TeamID).Order("action").Find(&audit).Error)
	require.Len(t, audit, 2)
	for i, r := range audit {
		require.Equal(t, []string{"import", "remove"}[i], r.Action)
		require.Equal(t, f.actor.UserID, r.ActorID)
		require.Equal(t, f.actor.MembershipID, r.MembershipID)
		require.Equal(t, id, r.ImportID)
		require.Equal(t, f.app, r.ApplicationID)
		require.Equal(t, in.TargetID, r.TargetID)
		require.Equal(t, in.TargetVersion, r.TargetVersion)
		require.Equal(t, f.cluster, r.ClusterUID)
		require.Equal(t, f.namespace, r.NamespaceUID)
		require.Equal(t, f.uid, r.UID)
		require.False(t, r.CreatedAt.IsZero())
	}
}
