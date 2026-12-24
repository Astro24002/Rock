package resources

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTopologyControllerChains(t *testing.T) {
	for _, tc := range []struct{ root, middle string }{
		{"Deployment", "ReplicaSet"}, {"CronJob", "Job"}, {"StatefulSet", ""}, {"DaemonSet", ""},
	} {
		t.Run(tc.root, func(t *testing.T) {
			root, middle, pod, sibling := uuid.New(), uuid.New(), uuid.New(), uuid.New()
			kind := func(k string) string { return strings.ToLower(k) + "s" }
			items := map[string]string{kind(tc.root): fmt.Sprintf(`{
				"metadata":{"namespace":"dev","name":"root","uid":%q},
				"spec":{"template":{"spec":{"containers":[{"name":"private-template"}]}}}
			}`, root)}
			parent, parentKind, parentName := root, tc.root, "root"
			if tc.middle != "" {
				items[kind(tc.middle)] = fmt.Sprintf(`{"metadata":{"namespace":"dev","name":"middle","uid":%q,
					"ownerReferences":[{"controller":true,"kind":%q,"name":"root","uid":%q}]}}`, middle, tc.root, root)
				parent, parentKind, parentName = middle, tc.middle, "middle"
			}
			instance := func(id uuid.UUID, name string, owner uuid.UUID) string {
				return fmt.Sprintf(`{"metadata":{"namespace":"dev","name":%q,"uid":%q,"labels":{"app":"root"},
					"ownerReferences":[{"kind":"Job","uid":%q},{"controller":true,"kind":%q,"name":%q,"uid":%q}]},
					"spec":{"initContainers":[{"name":"setup"}],"containers":[{"name":%q,"image":"private-image","env":[{"value":"private-env"}]}]},
					"status":{"phase":"Pending","podIP":"10.42.0.7","message":"private-message"}}`, name, id, root, parentKind, parentName, owner, name+"-app")
			}
			items["pods"] = strings.Join([]string{instance(sibling, "worker", parent), instance(pod, "api", parent),
				instance(uuid.New(), "orphan", uuid.New())}, ",")
			r := testReader(t, func(w http.ResponseWriter, req *http.Request) {
				if req.URL.Path == nsPath {
					io.WriteString(w, activeNS)
					return
				}
				k := path.Base(req.URL.Path)
				assert.Equal(t, workloadGroups[k]+"/namespaces/dev/"+k+"?limit=100", req.RequestURI)
				fmt.Fprintf(w, `{"items":[%s]}`, items[k])
			})
			graph, err := r.Topology(t.Context(), testTeam, "dev", kind(tc.root), "root", root)
			require.NoError(t, err)
			require.Equal(t, uuid.MustParse(nsUID), graph.NamespaceUID)
			require.Equal(t, []TopologyApplication{}, graph.Applications)
			want := 3
			if tc.middle != "" {
				want++
			}
			require.Len(t, graph.Nodes, want)
			require.Equal(t, root, graph.Nodes[0].UID)
			if tc.middle != "" {
				require.Equal(t, middle, graph.Nodes[1].UID)
				require.Equal(t, root, graph.Nodes[1].OwnerUID)
			}
			require.Equal(t, TopologyNode{UID: pod, Name: "api", Kind: "pods", OwnerUID: parent, Status: "Pending",
				Pod: &PodSummary{Phase: "Pending", PodIP: "10.42.0.7", Desired: 1}, Containers: []string{"setup", "api-app"}}, graph.Nodes[want-2])
			require.Equal(t, []string{"setup", "worker-app"}, graph.Nodes[want-1].Containers)
			raw, err := json.Marshal(graph)
			require.NoError(t, err)
			require.NotContains(t, string(raw), "private")
			require.NotContains(t, string(raw), nsUID)
			require.NotContains(t, string(raw), uuid.Nil.String())
			require.Contains(t, string(raw), `"owner_uid":"`+parent.String()+`"`)
			focused, err := r.Topology(t.Context(), testTeam, "dev", "pods", "api", pod)
			require.NoError(t, err)
			require.Equal(t, graph.Nodes[:want-1], focused.Nodes)
		})
	}
}

func TestTopologyFences(t *testing.T) {
	r := noRequests(t)
	uid := uuid.MustParse(podUID)
	_, err := r.Topology(t.Context(), testTeam, "dev", "secrets", "api", uid)
	require.ErrorIs(t, err, ErrKind)
	_, err = r.Topology(t.Context(), uuid.New(), "dev", "pods", "api", uid)
	require.ErrorIs(t, err, ErrDenied)
	_, err = r.Topology(t.Context(), testTeam, "dev", "pods", "api", uuid.Nil)
	require.ErrorIs(t, err, ErrChanged)
	for _, tc := range []struct {
		test, name string
		uid        uuid.UUID
		want       error
	}{
		{"recreated", "api", uuid.New(), ErrChanged}, {"different name", "worker", uid, ErrChanged},
		{"revoked", "api", uid, ErrDenied}, {"forbidden", "api", uid, ErrRBAC}, {"oversize", "api", uid, ErrLimit},
	} {
		t.Run(tc.test, func(t *testing.T) {
			mux := http.NewServeMux()
			r := testReader(t, mux.ServeHTTP)
			writeFixture(t, r.policy+".new", `[]`)
			mux.HandleFunc(nsPath, func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, activeNS) })
			mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, `{"items":[]}`) })
			mux.HandleFunc(podsPath, func(w http.ResponseWriter, _ *http.Request) {
				switch tc.test {
				case "revoked":
					assert.NoError(t, os.Rename(r.policy+".new", r.policy))
				case "forbidden":
					http.Error(w, "private", 403)
					return
				case "oversize":
					io.WriteString(w, `{"items":[`+strings.Repeat(`{},`, 100)+`{}]}`)
					return
				}
				io.WriteString(w, podPage)
			})
			graph, err := r.Topology(t.Context(), testTeam, "dev", "pods", tc.name, tc.uid)
			require.ErrorIs(t, err, tc.want)
			require.Empty(t, graph)
		})
	}
}

func TestTopologyBoundedLists(t *testing.T) {
	var active, calls atomic.Int32
	barrier := make(chan struct{})
	r := testReader(t, func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == nsPath {
			io.WriteString(w, activeNS)
			return
		}
		assert.LessOrEqual(t, active.Add(1), int32(3))
		defer active.Add(-1)
		if calls.Add(1) == 3 {
			close(barrier)
		}
		select {
		case <-req.Context().Done():
			return
		case <-barrier:
		}
		if req.URL.Path == podsPath {
			io.WriteString(w, podPage)
		} else {
			io.WriteString(w, `{"items":[]}`)
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	graph, err := r.Topology(ctx, testTeam, "dev", "pods", "api", uuid.MustParse(podUID))
	require.NoError(t, err)
	require.Len(t, graph.Nodes, 1)
	require.EqualValues(t, 7, calls.Load())
}

func TestTopologyCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r := testReader(t, func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == nsPath {
			io.WriteString(w, activeNS)
			return
		}
		cancel()
		<-req.Context().Done()
	})
	graph, err := r.Topology(ctx, testTeam, "dev", "pods", "api", uuid.MustParse(podUID))
	require.ErrorIs(t, err, context.Canceled)
	require.Empty(t, graph)
}

func TestTopologyAggregateLimits(t *testing.T) {
	root := topologyItem{TopologyNode: TopologyNode{UID: uuid.New(), Kind: "jobs", Name: "run"}}
	pods := make([]topologyItem, 2500)
	for i := range pods {
		pods[i] = topologyItem{TopologyNode: TopologyNode{UID: uuid.New(), Kind: "pods", Name: fmt.Sprintf("run-%04d", i), OwnerUID: root.UID}, owner: "Job/run"}
	}
	build := func(pods []topologyItem) (Topology, error) {
		return buildTopology([][]topologyItem{{root}, pods}, uuid.MustParse(nsUID), root.Kind, root.Name, root.UID)
	}
	graph, err := build(pods[:2499])
	require.NoError(t, err)
	require.Len(t, graph.Nodes, 2500)
	graph, err = build(pods)
	require.ErrorIs(t, err, ErrLimit)
	require.Empty(t, graph)
	for i := range pods {
		pods[i].Containers = []string{"setup", "app", "proxy", "metrics", "logs"}
	}
	graph, err = build(pods[:2001])
	require.ErrorIs(t, err, ErrLimit)
	require.Empty(t, graph)
}
