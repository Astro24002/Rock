package delivery

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/credential"
)

type directFixture struct {
	lease         Lease
	cfg           credential.KubeConfig
	deny, expired bool
	lookups       int
}

func (f *directFixture) ClaimDeployment(context.Context, time.Time) (Lease, error) {
	return f.lease, nil
}
func (f *directFixture) DeploymentTarget(context.Context, Deployment, Plan) (credential.KubeConfig, []byte, error) {
	f.lookups++
	return f.cfg, []byte("local-token"), nil
}
func (f *directFixture) RecheckImages(context.Context, Deployment) error {
	if f.deny {
		return ErrInvalid
	}
	return nil
}
func (f *directFixture) RecordDeployment(_ context.Context, _ Lease, e Event, release bool, _ time.Time) error {
	if !release && f.expired {
		return ErrConflict
	}
	f.lease.Deployment.Status = e.Status
	f.lease.Events = append(f.lease.Events, e)
	return nil
}

func TestControllerRejectsRestrictedSnapshotsBeforeTarget(t *testing.T) {
	for _, p := range []Plan{
		{Protection: "production", AccessLevel: "normal"},
		{Protection: "production", AccessLevel: "approval"},
		{Protection: "staging", AccessLevel: "approval"},
		{Protection: "test", AccessLevel: "invalid"},
		{Protection: "unknown", AccessLevel: "normal"},
	} {
		p.Renderer = "stateless-v1"
		raw, err := json.Marshal(p)
		require.NoError(t, err)
		f := &directFixture{lease: Lease{Deployment: Deployment{Generation: 1, Status: "queued", Snapshot: raw, PlanHash: Hash(p)}}}
		require.NoError(t, (Controller{Store: f}).Once(context.Background()))
		require.Equal(t, "failed", f.lease.Deployment.Status)
		require.Len(t, f.lease.Events, 1)
		require.Equal(t, "AUTHORITY_CHANGED", f.lease.Events[0].Code)
		require.Zero(t, f.lookups)
	}
}

func TestReplicaTimeoutIdentifiesUnreadyComponent(t *testing.T) {
	now := time.Now().UTC()
	lease := Lease{Deployment: Deployment{CreatedAt: now}}
	component := func(name string, ready bool) PlannedComponent {
		return PlannedComponent{Name: name, Changes: []Change{
			{Kind: "Deployment", Action: "unchanged", Ready: ready},
			{Kind: "Service", Action: "unchanged"},
		}}
	}
	plan := Plan{Components: []PlannedComponent{component("frontend", true), component("backend", false)}}
	_, _, waiting := nextChange(lease, plan, plan, now)
	require.Equal(t, Event{Status: "observing", Code: "WAITING_FOR_REPLICAS", Component: "backend", Kind: "Deployment"}, waiting)
	_, _, failed := nextChange(lease, plan, plan, now.Add(15*time.Minute))
	require.Equal(t, Event{Status: "failed", Code: "ROLLOUT_TIMEOUT", Component: "backend", Kind: "Deployment"}, failed)
	_, _, invalid := nextChange(lease, plan, Plan{}, now)
	require.Equal(t, Event{Status: "uncertain", Code: "INVALID_SNAPSHOT"}, invalid)
}

func TestDirectReconcile(t *testing.T) {
	for _, scenario := range []string{"confirmed", "lost", "expired", "digest"} {
		t.Run(scenario, func(t *testing.T) {
			b := Binding{ID: uuid.New(), TeamID: uuid.New(), Namespace: "test", ClusterUID: uuid.New(), NamespaceUID: uuid.New(), Version: 1}
			p := Plan{Binding: b, ReleaseID: uuid.New(), Renderer: "stateless-v1", Resources: Resources{Replicas: 2, CPUMilli: 500, MemoryMi: 512}, TargetVersion: 1, ExpiresAt: time.Now().UTC().Add(time.Minute)}
			p.Protection, p.AccessLevel = "test", "normal"
			for _, name := range []string{"portal-backend", "portal-frontend"} {
				p.Components = append(p.Components, PlannedComponent{ID: uuid.New(), Name: name, Image: "registry.example/team/api@sha256:" + strings.Repeat("b", 64), Port: 8080, Changes: []Change{{Kind: "Deployment", Action: "create"}, {Kind: "Service", Action: "create"}}})
			}
			raw, err := json.Marshal(p)
			require.NoError(t, err)
			d := Deployment{ID: uuid.New(), TeamID: b.TeamID, BindingID: b.ID, Generation: 1, ConfigVersion: 1, ReleaseID: p.ReleaseID, Snapshot: raw, PlanHash: Hash(p), Status: "queued", CreatedAt: time.Now().UTC()}
			var mu sync.Mutex
			objects := map[string]object{}
			var writes atomic.Int32
			var ready atomic.Bool
			var replace atomic.Bool
			var replaced bool
			var logReads atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				if r.Header.Get("Authorization") != "Bearer local-token" {
					t.Error("token")
					w.WriteHeader(403)
					return
				}
				path := r.URL.Path
				if r.Method == "GET" {
					if path == "/api/v1/namespaces/test/pods/portal-backend-0/log" {
						logReads.Add(1)
						if q := r.URL.Query(); q.Get("tailLines") != "200" || q.Get("limitBytes") != "65536" || q.Get("container") != "app" || q.Get("sinceSeconds") != "900" {
							t.Error("unexpected log parameters")
						}
						replaced = replace.Load()
						fmt.Fprint(w, "service up\nAuthorization: Bearer private\nlocal-token")
						return
					}
					for name, id := range map[string]uuid.UUID{"kube-system": b.ClusterUID, b.Namespace: b.NamespaceUID} {
						if path == "/api/v1/namespaces/"+name {
							fmt.Fprintf(w, `{"metadata":{"name":%q,"uid":%q},"status":{"phase":"Active"}}`, name, id)
							return
						}
					}
					if obj, ok := objects[path]; ok {
						if ready.Load() {
							obj["status"] = object{"observedGeneration": 1, "replicas": 2, "updatedReplicas": 2, "readyReplicas": 2, "availableReplicas": 2}
						}
						json.NewEncoder(w).Encode(obj)
						return
					}
					if strings.HasSuffix(path, "/replicasets") || strings.HasSuffix(path, "/pods") {
						if !strings.Contains(r.URL.Query().Get("labelSelector"), b.ID.String()) {
							t.Error("missing binding selector")
						}
						kind := "ReplicaSetList"
						var items []object
						for _, c := range p.Components {
							meta := objects["/apis/apps/v1/namespaces/test/deployments/"+c.Name]["metadata"].(object)
							if strings.HasSuffix(path, "/replicasets") {
								items = append(items, object{"metadata": object{"uid": c.ID, "namespace": b.Namespace, "labels": meta["labels"], "ownerReferences": []object{{"controller": true, "kind": "Deployment", "uid": meta["uid"]}}}})
								continue
							}
							kind = "PodList"
							for i := 0; i < 3; i++ {
								parent := c.ID
								if i == 2 {
									parent = uuid.New()
								}
								id := uuid.NewSHA1(c.ID, []byte{byte(i)})
								if replaced {
									id = uuid.New()
								}
								pm := object{"name": fmt.Sprintf("%s-%d", c.Name, i), "uid": id, "namespace": b.Namespace, "labels": meta["labels"], "ownerReferences": []object{{"controller": true, "kind": "ReplicaSet", "uid": parent}}}
								items = append(items, object{"metadata": pm, "status": object{"phase": "Running", "conditions": []object{{"type": "Ready", "status": "True"}}, "containerStatuses": []object{{"name": "app", "ready": true, "imageID": c.Image}}}})
							}
						}
						json.NewEncoder(w).Encode(object{"kind": kind, "items": items})
						return
					}
					w.WriteHeader(404)
					fmt.Fprintf(w, `{"kind":"Status","reason":"NotFound","details":{"name":%q}}`, path[strings.LastIndex(path, "/")+1:])
					return
				}
				if r.Method != "POST" {
					t.Error("unexpected mutation")
					w.WriteHeader(405)
					return
				}
				var obj object
				if json.NewDecoder(r.Body).Decode(&obj) != nil {
					t.Error("invalid request")
					return
				}
				meta := obj["metadata"].(map[string]any)
				key := path + "/" + meta["name"].(string)
				if objects[key] != nil {
					t.Error("repeated mutation")
				}
				meta["uid"] = uuid.NewString()
				meta["generation"] = 1
				meta["resourceVersion"] = "1"
				if scenario != "lost" {
					objects[key] = obj
				}
				if writes.Add(1) == 1 {
					panic(http.ErrAbortHandler)
				}
				w.WriteHeader(201)
			}))
			defer server.Close()
			f := &directFixture{lease: Lease{Deployment: d}, expired: scenario == "expired", deny: scenario == "digest", cfg: credential.KubeConfig{Namespace: b.Namespace, Version: 1, Endpoint: server.URL, CAPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))}}
			ctl := Controller{Store: f}
			ctx := context.Background()
			if f.expired {
				require.ErrorIs(t, ctl.Once(ctx), ErrConflict)
				require.Zero(t, writes.Load())
				return
			}
			require.NoError(t, ctl.Once(ctx))
			if f.deny {
				require.Zero(t, writes.Load())
				require.Equal(t, "failed", f.lease.Deployment.Status)
				return
			}
			require.Equal(t, "UNCONFIRMED", f.lease.Events[1].Code)
			require.NoError(t, ctl.Once(ctx))
			if scenario == "lost" {
				require.Equal(t, "uncertain", f.lease.Deployment.Status)
				require.EqualValues(t, 1, writes.Load())
				return
			}
			for i := 0; i < 3; i++ {
				require.NoError(t, ctl.Once(ctx))
			}
			require.Equal(t, "observing", f.lease.Deployment.Status)
			ready.Store(true)
			require.NoError(t, ctl.Once(ctx))
			require.Equal(t, "succeeded", f.lease.Deployment.Status)
			sample, err := p.Observe(ctx, f.cfg, []byte("local-token"))
			require.NoError(t, err)
			require.Equal(t, "healthy", sample.Health)
			require.Len(t, sample.Components, 2)
			for _, comp := range sample.Components {
				require.Len(t, comp.Instances, 2)
				require.Equal(t, 2, comp.Ready)
			}
			require.EqualValues(t, 4, writes.Load())
			uid := sample.Components[0].Instances[0].UID
			content, err := p.Logs(ctx, f.cfg, []byte("local-token"), uid)
			require.NoError(t, err)
			require.Equal(t, "service up\n[redacted]\n[redacted]", content)
			_, err = p.Logs(ctx, f.cfg, []byte("local-token"), uuid.New())
			require.ErrorIs(t, err, ErrConflict)
			require.EqualValues(t, 1, logReads.Load())
			replace.Store(true)
			content, err = p.Logs(ctx, f.cfg, []byte("local-token"), uid)
			require.ErrorIs(t, err, ErrConflict)
			require.Empty(t, content)
			require.EqualValues(t, 4, writes.Load())
			_, patch, err := p.mutation(d.ID, p.Components[0], Change{Action: "update", Kind: "Deployment", UID: "uid", ResourceVersion: "42"})
			require.NoError(t, err)
			tests := patch.([]object)
			require.Equal(t, "test", tests[0]["op"])
			require.Equal(t, "/metadata/uid", tests[0]["path"])
			require.Equal(t, "/metadata/resourceVersion", tests[1]["path"])

			// An old digest can disappear even when the cluster still runs it.
			p.Binding.Generation = 2
			p.RestoreFrom = &d.ID
			require.NoError(t, p.Inspect(ctx, f.cfg, []byte("local-token")))
			raw, err = json.Marshal(p)
			require.NoError(t, err)
			rollback := d
			rollback.ID, rollback.RestoreFrom, rollback.Generation = uuid.New(), &d.ID, 3
			rollback.Snapshot, rollback.PlanHash = raw, Hash(p)
			f.lease, f.deny = Lease{Deployment: rollback}, true
			require.NoError(t, ctl.Once(ctx))
			require.Equal(t, "failed", f.lease.Deployment.Status)
			require.Equal(t, "IMAGE_UNAVAILABLE", f.lease.Events[0].Code)
			f.lease, f.deny = Lease{Deployment: rollback}, false
			require.NoError(t, ctl.Once(ctx))
			require.Equal(t, "succeeded", f.lease.Deployment.Status)
			require.EqualValues(t, 4, writes.Load())
		})
	}
}
