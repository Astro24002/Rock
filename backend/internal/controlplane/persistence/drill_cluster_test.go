package persistence

import (
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"rock/internal/controlplane/credential"
)

// This HTTPS fixture retains the controller's actual writes across reconciliations.
// Only the test namespace exists. Inject a failed rollout until recovery.
type drillCluster struct {
	mu                     sync.Mutex
	resources              map[string]map[string]any
	offline, drift         atomic.Bool
	allowScale, autoscaled atomic.Bool
	writes                 atomic.Int32
	logReads               atomic.Int32
	onLog                  func()
	cluster, namespace     uuid.UUID
}

func newDrillCluster(t *testing.T) (*drillCluster, credential.KubeConfig) {
	c := &drillCluster{resources: make(map[string]map[string]any), cluster: uuid.New(), namespace: uuid.New()}
	server := httptest.NewTLSServer(c)
	t.Cleanup(server.Close)
	return c, credential.KubeConfig{Namespace: "test", Version: 1, Endpoint: server.URL, CAPEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))}
}

func drillContainer(obj map[string]any) map[string]any {
	spec := obj["spec"].(map[string]any)["template"].(map[string]any)["spec"].(map[string]any)
	return spec["containers"].([]any)[0].(map[string]any)
}

func (c *drillCluster) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.offline.Load() {
		w.WriteHeader(503)
		return
	}
	if r.Header.Get("Authorization") != "Bearer local-drill" {
		w.WriteHeader(403)
		return
	}
	key := r.URL.Path
	name := path.Base(key)
	encode := json.NewEncoder(w).Encode
	obj := c.resources[key]
	switch r.Method {
	case "GET":
		switch key {
		case "/apis/autoscaling/v2/namespaces/test/horizontalpodautoscalers":
			items := []any{}
			if c.autoscaled.Load() {
				items = append(items, map[string]any{"metadata": map[string]string{"namespace": "test"}, "spec": map[string]any{"scaleTargetRef": map[string]string{"kind": "Deployment", "name": "portal-backend"}}})
			}
			encode(map[string]any{"apiVersion": "autoscaling/v2", "kind": "HorizontalPodAutoscalerList", "items": items})
			return
		case "/api/v1/namespaces/test/pods/portal-backend-0/log":
			c.logReads.Add(1)
			if c.onLog != nil {
				c.onLog()
			}
			fmt.Fprintln(w, "running\nAuthorization: Bearer local-drill")
			return
		case "/api/v1/namespaces/test", "/api/v1/namespaces/kube-system":
			id := c.namespace
			if name == "kube-system" {
				id = c.cluster
			}
			fmt.Fprintf(w, `{"metadata":{"name":%q,"uid":%q},"status":{"phase":"Active"}}`, name, id)
			return
		case "/apis/apps/v1/namespaces/test/replicasets", "/api/v1/namespaces/test/pods":
			encode(c.instances(name == "pods"))
			return
		}
		if obj == nil {
			w.WriteHeader(404)
			fmt.Fprintf(w, `{"kind":"Status","reason":"NotFound","details":{"name":%q}}`, name)
			return
		}
		if name == "portal-backend" && obj["kind"] == "Deployment" && c.drift.Load() {
			container := drillContainer(obj)
			image := container["image"]
			container["image"] = "registry.example/foreign:latest"
			defer func() { container["image"] = image }()
		}
		encode(obj)
		return
	case "POST":
		if key != "/apis/apps/v1/namespaces/test/deployments" && key != "/api/v1/namespaces/test/services" || json.NewDecoder(r.Body).Decode(&obj) != nil {
			w.WriteHeader(400)
			return
		}
		meta := obj["metadata"].(map[string]any)
		name = meta["name"].(string)
		key += "/" + name
		if c.resources[key] != nil {
			w.WriteHeader(409)
			return
		}
		meta["uid"] = uuid.NewString()
	case "PATCH":
		var patch []struct {
			Op, Path string
			Value    any
		}
		if obj == nil || obj["kind"] != "Deployment" || r.Header.Get("Content-Type") != "application/json-patch+json" || json.NewDecoder(r.Body).Decode(&patch) != nil || (len(patch) != 4 && len(patch) != 7 && len(patch) != 8) {
			w.WriteHeader(400)
			return
		}
		meta := obj["metadata"].(map[string]any)
		for i, k := range []string{"uid", "resourceVersion"} {
			if patch[i].Op != "test" || patch[i].Path != "/metadata/"+k || patch[i].Value != meta[k] {
				w.WriteHeader(409)
				return
			}
		}
		// Maintenance may only set a marker and one operation-specific field.
		if len(patch) == 4 && (patch[2].Path != "/metadata/labels/rock.dev~1deployment-id" || (patch[3].Path != "/spec/replicas" && patch[3].Path != "/spec/template/metadata/labels/rock.dev~1deployment-id")) {
			w.WriteHeader(422)
			return
		}
		spec := obj["spec"].(map[string]any)
		container := drillContainer(obj)
		template := spec["template"].(map[string]any)["metadata"].(map[string]any)
		for _, op := range patch[2:] {
			if op.Op != "add" {
				w.WriteHeader(422)
				return
			}
			switch op.Path {
			case "/metadata/labels/rock.dev~1deployment-id":
				meta["labels"].(map[string]any)["rock.dev/deployment-id"] = op.Value
			case "/spec/template/metadata/labels/rock.dev~1deployment-id":
				template["labels"].(map[string]any)["rock.dev/deployment-id"] = op.Value
			case "/spec/replicas":
				spec["replicas"] = op.Value
			case "/spec/template/spec/containers/0/image":
				container["image"] = op.Value
			case "/spec/template/spec/containers/0/ports":
				container["ports"] = op.Value
			case "/spec/template/spec/containers/0/resources/limits":
				container["resources"].(map[string]any)["limits"] = op.Value
			default:
				w.WriteHeader(422)
				return
			}
		}
	default:
		w.WriteHeader(405)
		return
	}
	version := c.writes.Add(1)
	meta := obj["metadata"].(map[string]any)
	meta["resourceVersion"] = strconv.Itoa(int(version))
	meta["generation"] = version
	if obj["kind"] == "Deployment" {
		replicas := int(obj["spec"].(map[string]any)["replicas"].(float64))
		ready := replicas
		if name == "portal-backend" && replicas > 1 && !c.allowScale.Load() {
			ready--
		}
		obj["status"] = map[string]any{"observedGeneration": version, "replicas": replicas, "updatedReplicas": replicas, "availableReplicas": ready, "readyReplicas": ready}
	}
	c.resources[key] = obj
	w.WriteHeader(200)
}

func (c *drillCluster) instances(pods bool) map[string]any {
	type object = map[string]any
	var items []object
	kind := "ReplicaSetList"
	if pods {
		kind = "PodList"
	}
	for _, obj := range c.resources {
		if obj["kind"] != "Deployment" {
			continue
		}
		m := obj["metadata"].(object)
		status := obj["status"].(object)
		id := uuid.MustParse(m["uid"].(string))
		rs := uuid.NewSHA1(id, []byte(m["resourceVersion"].(string)))
		metadata := func(uid uuid.UUID, k string, parent uuid.UUID) object {
			return object{"namespace": "test", "uid": uid, "labels": m["labels"], "ownerReferences": []object{{"controller": true, "kind": k, "uid": parent}}}
		}
		if !pods {
			items = append(items, object{"metadata": metadata(rs, "Deployment", id)})
			continue
		}
		for i := 0; i < status["replicas"].(int); i++ {
			pod := metadata(uuid.NewSHA1(rs, []byte{byte(i)}), "ReplicaSet", rs)
			pod["name"] = fmt.Sprintf("%s-%d", m["name"], i)
			ready := i < status["readyReplicas"].(int)
			condition := "False"
			if ready {
				condition = "True"
			}
			items = append(items, object{"metadata": pod, "status": object{"phase": "Running", "conditions": []object{{"type": "Ready", "status": condition}}, "containerStatuses": []object{{"name": "app", "imageID": drillContainer(obj)["image"], "ready": ready}}}})
		}
	}
	return object{"kind": kind, "items": items}
}
