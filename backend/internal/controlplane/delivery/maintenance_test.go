package delivery

import (
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"rock/internal/controlplane/credential"
)

const (
	deployPath  = "/apis/apps/v1/namespaces/test/deployments/"
	servicePath = "/api/v1/namespaces/test/services/"
	hpaPath     = "/apis/autoscaling/v2/namespaces/test/horizontalpodautoscalers"
)

type maintenanceCluster struct {
	directFixture
	plan         Plan
	objects      map[string]object
	responses    atomic.Value
	lists        atomic.Int32
	patches      chan []object
	loseResponse atomic.Bool
}

func newMaintenanceCluster(t *testing.T, action string, names ...string) *maintenanceCluster {
	t.Helper()
	b := Binding{ID: uuid.New(), TeamID: uuid.New(), Mode: "direct", Namespace: "test", ClusterUID: uuid.New(), NamespaceUID: uuid.New(), Version: 1}
	p := Plan{Binding: b, Protection: "test", AccessLevel: "normal", ReleaseID: uuid.New(), Renderer: "stateless-v1", TargetVersion: 1,
		Resources: Resources{Replicas: 2, CPUMilli: 250, MemoryMi: 128}, ExpiresAt: time.Now().UTC().Add(time.Minute)}
	f := &maintenanceCluster{patches: make(chan []object, 10), objects: map[string]object{
		hpaPath: {"kind": "HorizontalPodAutoscalerList", "apiVersion": "autoscaling/v2", "items": []object{}},
	}}
	for name, uid := range map[string]uuid.UUID{"kube-system": b.ClusterUID, b.Namespace: b.NamespaceUID} {
		f.objects["/api/v1/namespaces/"+name] = object{"metadata": object{"name": name, "uid": uid}, "status": object{"phase": "Active"}}
	}
	old := uuid.New()
	for _, name := range names {
		c := PlannedComponent{ID: uuid.New(), Name: name, Image: "registry.example/api@sha256:" + strings.Repeat("a", 64), Port: 8080}
		p.Components = append(p.Components, c)
		for _, kind := range []string{"Deployment", "Service"} {
			path, body, err := p.mutation(old, c, Change{Kind: kind, Action: "create"})
			require.NoError(t, err)
			data, err := json.Marshal(body)
			require.NoError(t, err)
			var obj object
			require.NoError(t, json.Unmarshal(data, &obj))
			meta := obj["metadata"].(object)
			meta["uid"], meta["resourceVersion"], meta["generation"] = uuid.NewString(), "42", 1
			if kind == "Deployment" {
				obj["status"] = readyStatus(1, 2)
			}
			f.objects[path+"/"+name] = obj
		}
	}
	if action != "" {
		p.Maintenance = &Maintenance{Action: action, BeforeReplicas: 2}
	}
	if action == "scale" {
		p.Resources.Replicas = 3
	}
	f.plan = p
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer local-token" {
			t.Error("unexpected authorization")
			w.WriteHeader(403)
			return
		}
		if r.Method == "PATCH" && strings.HasPrefix(r.URL.Path, deployPath) {
			var patch []object
			if r.Header.Get("Content-Type") != "application/json-patch+json" || r.URL.Query().Get("fieldManager") != directManager || json.NewDecoder(r.Body).Decode(&patch) != nil {
				t.Error("invalid PATCH")
			}
			f.patches <- patch
			if f.loseResponse.Load() {
				panic(http.ErrAbortHandler)
			}
			w.WriteHeader(200)
			return
		}
		if r.Method != "GET" {
			t.Error("unexpected write", r.Method, r.URL.Path)
			w.WriteHeader(405)
			return
		}
		if r.URL.Path == hpaPath {
			f.lists.Add(1)
			if r.URL.RawQuery != "limit=100" {
				t.Error("unexpected HPA query", r.URL.RawQuery)
			}
		}
		body, ok := f.responses.Load().(map[string][]byte)[r.URL.Path]
		if !ok {
			w.WriteHeader(403)
			return
		}
		w.Write(body)
	}))
	t.Cleanup(server.Close)
	f.cfg = credential.KubeConfig{Namespace: b.Namespace, Version: 1, Endpoint: server.URL, CAPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))}
	return f
}

func readyStatus(generation, n int) object {
	return object{"observedGeneration": generation, "replicas": n, "updatedReplicas": n, "readyReplicas": n, "availableReplicas": n}
}

// Publish an immutable TLS response set so tests can model independent API
// observations, including a lost response or a partially applied mutation.
func (f *maintenanceCluster) publish(t *testing.T) {
	t.Helper()
	responses := map[string][]byte{}
	for path, obj := range f.objects {
		data, err := json.Marshal(obj)
		require.NoError(t, err)
		responses[path] = data
	}
	f.responses.Store(responses)
}

func (f *maintenanceCluster) preview(t *testing.T) error {
	t.Helper()
	f.publish(t)
	if f.plan.Maintenance == nil {
		return f.plan.InspectDirect(t.Context(), f.cfg, []byte("local-token"))
	}
	return f.plan.InspectMaintenance(t.Context(), f.cfg, []byte("local-token"))
}

func (f *maintenanceCluster) queue(t *testing.T) {
	t.Helper()
	require.NoError(t, f.preview(t))
	p := f.plan
	raw, err := json.Marshal(p)
	require.NoError(t, err)
	f.lease.Deployment = Deployment{ID: uuid.New(), TeamID: p.Binding.TeamID, BindingID: p.Binding.ID, Generation: 1, ConfigVersion: 1,
		ReleaseID: p.ReleaseID, Snapshot: raw, PlanHash: Hash(p), Status: "queued", CreatedAt: time.Now().UTC()}
}

func (f *maintenanceCluster) once(t *testing.T, code string) {
	t.Helper()
	f.publish(t)
	require.NoError(t, (Controller{Store: f}).Once(t.Context()))
	require.Equal(t, code, f.lease.Events[len(f.lease.Events)-1].Code)
}

func (f *maintenanceCluster) applied(name string) {
	obj := f.objects[deployPath+name]
	meta, spec := obj["metadata"].(object), obj["spec"].(object)
	meta["generation"], meta["resourceVersion"] = 2, "43"
	meta["labels"].(object)["rock.dev/deployment-id"] = f.lease.Deployment.ID.String()
	if f.plan.Maintenance.Action == "restart" {
		spec["template"].(object)["metadata"].(object)["labels"].(object)["rock.dev/deployment-id"] = f.lease.Deployment.ID.String()
	} else {
		spec["replicas"] = f.plan.Resources.Replicas
	}
}

func TestMaintenanceReconcile(t *testing.T) {
	for _, action := range []string{"restart", "scale"} {
		t.Run(action, func(t *testing.T) {
			f := newMaintenanceCluster(t, action, "portal-api", "portal-ui")
			f.queue(t)
			id := f.lease.Deployment.ID.String()
			field, last := "restart", object{"op": "add", "path": "/spec/template/metadata/labels/rock.dev~1deployment-id", "value": id}
			if action == "scale" {
				field, last = "replicas", object{"op": "add", "path": "/spec/replicas", "value": float64(3)}
			}
			for _, c := range f.plan.Components {
				d := c.Changes[0]
				require.Equal(t, "update", d.Action)
				require.Equal(t, []string{field}, d.Fields)
				require.Equal(t, "unchanged", c.Changes[1].Action)
				f.loseResponse.Store(true)
				f.once(t, "UNCONFIRMED")
				require.Len(t, f.patches, 1)
				require.Equal(t, []object{
					{"op": "test", "path": "/metadata/uid", "value": d.UID},
					{"op": "test", "path": "/metadata/resourceVersion", "value": "42"},
					{"op": "add", "path": "/metadata/labels/rock.dev~1deployment-id", "value": id}, last,
				}, <-f.patches)
				f.applied(c.Name)
				f.once(t, "WAITING_FOR_REPLICAS")
				require.Empty(t, f.patches)
				f.objects[deployPath+c.Name]["status"] = readyStatus(2, f.plan.Resources.Replicas)
			}
			f.once(t, "ROLLOUT_READY")
			require.Equal(t, "succeeded", f.lease.Deployment.Status)
			require.EqualValues(t, 3, f.lists.Load())
			require.Empty(t, f.patches)
		})
	}
}

func TestMaintenanceRequiresStableOwnedBaseline(t *testing.T) {
	for _, scenario := range []string{"unready", "rolling", "paused", "failed", "owner", "helm", "wrongTeam", "wrongTemplate", "service", "image", "wrongBefore", "alreadyScaled", "noChange", "invalidRestart"} {
		t.Run(scenario, func(t *testing.T) {
			f := newMaintenanceCluster(t, "scale", "portal-api", "portal-ui")
			d := f.objects[deployPath+"portal-ui"]
			meta, spec, status := d["metadata"].(object), d["spec"].(object), d["status"].(object)
			template := spec["template"].(object)
			switch scenario {
			case "unready":
				status["readyReplicas"] = 1
			case "rolling":
				meta["generation"] = 2
			case "paused":
				spec["paused"] = true
			case "failed":
				status["conditions"] = []object{{"type": "ReplicaFailure", "status": "True"}}
			case "owner":
				meta["ownerReferences"] = []object{{"controller": true}}
			case "helm":
				meta["annotations"] = object{"meta.helm.sh/release-name": "external"}
			case "wrongTeam":
				meta["labels"].(object)["rock.dev/team-id"] = uuid.NewString()
			case "wrongTemplate":
				template["metadata"].(object)["labels"].(object)["rock.dev/component-id"] = uuid.NewString()
			case "service":
				f.objects[servicePath+"portal-ui"]["spec"].(object)["ports"].([]any)[0].(object)["port"] = 9999
			case "image":
				template["spec"].(object)["containers"].([]any)[0].(object)["image"] = "other"
			case "wrongBefore":
				spec["replicas"], d["status"] = 4, readyStatus(1, 4)
			case "alreadyScaled":
				spec["replicas"], d["status"] = 3, readyStatus(1, 3)
			case "noChange":
				f.plan.Resources.Replicas = 2
			case "invalidRestart":
				f.plan.Maintenance.Action = "restart"
			}
			require.Error(t, f.preview(t))
			require.Empty(t, f.plan.Components[0].Changes)
			require.Empty(t, f.patches)
		})
	}
}

func TestMaintenanceWorkerReinspection(t *testing.T) {
	for _, scenario := range []string{"uid", "rv", "unready", "before", "service", "delegated", "noMark", "noRestart", "noScale", "unexpectedRestart", "replaced", "lost"} {
		t.Run(scenario, func(t *testing.T) {
			action := "scale"
			if scenario == "noRestart" || scenario == "lost" {
				action = "restart"
			}
			f := newMaintenanceCluster(t, action, "portal-api")
			f.queue(t)
			d := f.objects[deployPath+"portal-api"]
			meta, spec := d["metadata"].(object), d["spec"].(object)
			code := "RESOURCE_CHANGED"
			switch scenario {
			case "uid":
				meta["uid"] = uuid.NewString()
			case "rv":
				meta["resourceVersion"] = "43"
			case "unready":
				d["status"].(object)["readyReplicas"] = 0
			case "before":
				spec["replicas"], d["status"] = 1, readyStatus(1, 1)
			case "service":
				f.objects[servicePath+"portal-api"]["metadata"].(object)["uid"] = uuid.NewString()
			case "delegated":
				meta["managedFields"] = []object{{"subresource": "scale"}}
				code = "REPLICA_MANAGED"
			default:
				f.once(t, "SUBMITTED")
				require.Len(t, f.patches, 1)
				<-f.patches
				code = "WRITE_NOT_CONFIRMED"
				if scenario != "lost" {
					f.applied("portal-api")
					d["status"] = readyStatus(2, f.plan.Resources.Replicas)
				}
				switch scenario {
				case "noMark":
					meta["labels"].(object)["rock.dev/deployment-id"] = uuid.NewString()
				case "noRestart", "unexpectedRestart":
					spec["template"].(object)["metadata"].(object)["labels"].(object)["rock.dev/deployment-id"] = uuid.NewString()
				case "noScale":
					spec["replicas"], d["status"] = 2, readyStatus(2, 2)
				case "replaced":
					meta["uid"] = uuid.NewString()
				}
			}
			f.once(t, code)
			require.Empty(t, f.patches)
			last := f.lease.Events[len(f.lease.Events)-1]
			require.Equal(t, "portal-api", last.Component)
			if scenario == "service" {
				require.Equal(t, "Service", last.Kind)
			} else {
				require.Equal(t, "Deployment", last.Kind)
			}
			if code == "WRITE_NOT_CONFIRMED" {
				require.Equal(t, "uncertain", f.lease.Deployment.Status)
				require.Len(t, f.lease.Events, 3)
			} else {
				require.Len(t, f.lease.Events, 1)
			}
		})
	}
}

func hpaFor(name string) []object {
	return []object{{"metadata": object{"namespace": "test"}, "spec": object{"scaleTargetRef": object{"kind": "Deployment", "name": name, "apiVersion": "apps/v1"}}}}
}

func TestMaintenanceHPAFailsClosed(t *testing.T) {
	for _, scenario := range []string{"denied", "truncated", "oversize", "missingItems", "badItem", "wrongKind", "wrongNamespace"} {
		t.Run(scenario, func(t *testing.T) {
			f := newMaintenanceCluster(t, "restart", "portal-api")
			list := f.objects[hpaPath]
			switch scenario {
			case "denied":
				delete(f.objects, hpaPath)
			case "truncated":
				list["metadata"] = object{"continue": "next"}
			case "oversize":
				list["unused"] = strings.Repeat("x", 2<<20)
			case "missingItems":
				delete(list, "items")
			case "badItem":
				list["items"] = []object{{"metadata": object{"namespace": "test"}}}
			case "wrongKind":
				list["kind"] = "Status"
			case "wrongNamespace":
				items := hpaFor("other")
				items[0]["metadata"] = object{"namespace": "wrong"}
				list["items"] = items
			}
			require.ErrorIs(t, f.preview(t), credential.ErrClusterUnavailable)
		})
	}
}

func TestReplicaAuthorityBeforePreviewAndWrite(t *testing.T) {
	for _, action := range []string{"restart", "scale", ""} {
		t.Run("action="+action, func(t *testing.T) {
			f := newMaintenanceCluster(t, action, "portal-api", "portal-ui")
			if action == "" {
				f.plan.Resources.Replicas = 3
			}
			meta := f.objects[deployPath+"portal-ui"]["metadata"].(object)
			fields := object{"f:spec": object{"f:replicas": object{}}}
			meta["managedFields"] = []object{{"manager": "other-controller", "fieldsV1": fields}}
			require.ErrorIs(t, f.preview(t), ErrReplicaManaged)
			meta["managedFields"] = []object{{"manager": directManager, "fieldsV1": fields}, {"manager": "kube-controller-manager", "subresource": "status"}}
			list := f.objects[hpaPath]
			list["items"] = hpaFor("portal-ui")
			require.ErrorIs(t, f.preview(t), ErrReplicaManaged)
			list["items"] = hpaFor("other")
			f.queue(t)
			if action != "" {
				f.once(t, "SUBMITTED")
				require.Len(t, f.patches, 1)
				<-f.patches
				f.applied("portal-api")
				f.objects[deployPath+"portal-api"]["status"] = readyStatus(2, f.plan.Resources.Replicas)
			}
			list["items"] = hpaFor("portal-ui")
			before := len(f.lease.Events)
			f.once(t, "REPLICA_MANAGED")
			require.Len(t, f.lease.Events, before+1)
			require.Empty(t, f.patches)
		})
	}
}

func TestDirectReplicaPatchScope(t *testing.T) {
	for _, scale := range []bool{false, true} {
		f := newMaintenanceCluster(t, "", "portal-api")
		if scale {
			f.plan.Resources.Replicas = 3
		} else {
			f.plan.Components[0].Image = "new-image"
			f.objects[deployPath+"portal-api"]["metadata"].(object)["managedFields"] = []object{{"subresource": "scale"}}
			delete(f.objects, hpaPath)
		}
		f.publish(t)
		require.NoError(t, f.plan.Inspect(t.Context(), f.cfg, []byte("local-token")))
		require.Zero(t, f.lists.Load())
		f.queue(t)
		f.once(t, "SUBMITTED")
		require.Len(t, f.patches, 1)
		patch := <-f.patches
		require.Equal(t, scale, slices.ContainsFunc(patch, func(op object) bool { return op["path"] == "/spec/replicas" }))
		if scale {
			require.EqualValues(t, 2, f.lists.Load())
		} else {
			require.Zero(t, f.lists.Load())
		}
	}
}
