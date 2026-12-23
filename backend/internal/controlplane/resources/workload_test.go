package resources

import (
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func readWorkload(t *testing.T, group, kind, item string) Workload {
	t.Helper()
	r := testReader(t, func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == nsPath {
			io.WriteString(w, activeNS)
			return
		}
		assert.Equal(t, group+"/namespaces/dev/"+kind, req.URL.Path)
		io.WriteString(w, `{"items":[`+item+`]}`)
	})
	items, err := r.List(t.Context(), testTeam, "dev", kind)
	require.NoError(t, err)
	require.Len(t, items, 1)
	return items[0]
}

func TestPodViewExcludesPrivateFields(t *testing.T) {
	const pod = `{
		"metadata":{
			"name":"api","namespace":"dev","uid":"` + podUID + `","creationTimestamp":"2026-01-01T00:00:00Z",
			"annotations":{"config":"private-annotation"},"labels":{"token":"private-label"},
			"ownerReferences":[{"kind":"Job","name":"other"},{"kind":"ReplicaSet","name":"api-rs","controller":true}]
		},
		"spec":{
			"nodeName":"node-a","serviceAccountName":"private-account",
			"initContainers":[{"name":"setup","image":"setup:1","args":["private-arg"]}],
			"containers":[
				{"name":"api","image":"api:2","command":["private-command"],
				 "env":[{"name":"PASSWORD","value":"private-value"}],"envFrom":[{"secretRef":{"name":"private-ref"}}]},
				{"name":"proxy","image":"proxy:3"}
			]
		},
		"status":{
			"phase":"Running","podIP":"10.0.0.1","message":"private-message",
			"initContainerStatuses":[{"name":"setup","ready":true,"restartCount":1,"state":{"terminated":{"reason":"Completed"}}}],
			"containerStatuses":[
				{"name":"proxy","ready":true,"state":{"running":{}}},
				{"name":"api","imageID":"registry/api@sha256:abcd","restartCount":4,
				 "state":{"waiting":{"reason":"CrashLoopBackOff","message":"private-wait"}},
				 "lastState":{"terminated":{"reason":"OOMKilled","message":"private-termination"}}}
			]
		}
	}`
	view := readWorkload(t, "/api/v1", "pods", pod)
	raw, err := json.Marshal(view)
	require.NoError(t, err)
	require.JSONEq(t, `{
		"uid":"`+podUID+`","name":"api","created":"2026-01-01T00:00:00Z","owner":"ReplicaSet/api-rs","node":"node-a",
		"status":"NotReady","phase":"Running","pod_ip":"10.0.0.1","reason":"CrashLoopBackOff","ready":1,"desired":2,"restarts":5,
		"containers":[
			{"name":"setup","image":"setup:1","init":true,"ready":true,"restarts":1,"state":"Completed"},
			{"name":"api","image":"api:2","image_id":"registry/api@sha256:abcd","init":false,"ready":false,
			 "restarts":4,"state":"CrashLoopBackOff","last_reason":"OOMKilled"},
			{"name":"proxy","image":"proxy:3","init":false,"ready":true,"restarts":0,"state":"Running"}
		]
	}`, string(raw))
}

func TestControllerWorkloads(t *testing.T) {
	updated, available := 3, 0
	const (
		apps  = "/apis/apps/v1"
		batch = "/apis/batch/v1"
		tmpl  = `"template":{"spec":{"containers":[{"name":"app","image":"app:1"}]}}`
		cron  = `"schedule":"0 * * * *","jobTemplate":{"spec":{` + tmpl + `}}`
	)
	for _, tc := range []struct {
		name, group, kind string
		spec, status      string
		want              Workload
	}{
		{"deployment", apps, "deployments", `"replicas":3,"strategy":{"type":"RollingUpdate"},` + tmpl, `{"readyReplicas":2,"updatedReplicas":3}`,
			Workload{Status: "NotReady", Ready: 2, Desired: 3, Strategy: "RollingUpdate", Updated: &updated, Available: &available}},
		{"default replicas", apps, "replicasets", tmpl, `{"readyReplicas":1}`,
			Workload{Status: "Ready", Ready: 1, Desired: 1}},
		{"scaled down", apps, "statefulsets", `"replicas":0,` + tmpl, `{}`,
			Workload{Status: "Idle"}},
		{"daemon nodes", apps, "daemonsets", tmpl, `{"desiredNumberScheduled":4,"numberReady":4}`,
			Workload{Status: "Ready", Ready: 4, Desired: 4}},
		{"pending job", batch, "jobs", tmpl, `{}`,
			Workload{Status: "Pending", Desired: 1}},
		{"active job", batch, "jobs", `"completions":3,` + tmpl, `{"active":1,"succeeded":1}`,
			Workload{Status: "Running", Ready: 1, Desired: 3}},
		{"suspended job", batch, "jobs", `"suspend":true,` + tmpl, `{}`,
			Workload{Status: "Suspended", Desired: 1}},
		{"complete job", batch, "jobs", `"completions":2,` + tmpl, `{"succeeded":2,"conditions":[{"type":"Complete","status":"True"}]}`,
			Workload{Status: "Complete", Ready: 2, Desired: 2}},
		{"failed job", batch, "jobs", tmpl, `{"conditions":[{"type":"Failed","status":"True","reason":"BackoffLimitExceeded","message":"private"},{"type":"Complete","status":"False"}]}`,
			Workload{Status: "Failed", Reason: "BackoffLimitExceeded", Desired: 1}},
		{"scheduled cronjob", batch, "cronjobs", cron, `{"active":[{"name":"job-1"}]}`,
			Workload{Status: "Scheduled", Schedule: "0 * * * *"}},
		{"suspended cronjob", batch, "cronjobs", `"suspend":true,` + cron, `{}`,
			Workload{Status: "Suspended", Schedule: "0 * * * *"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			item := `{"metadata":{"namespace":"dev","name":"app","uid":"` + podUID + `"},"spec":{` + tc.spec + `},"status":` + tc.status + `}`
			got := readWorkload(t, tc.group, tc.kind, item)
			want := tc.want
			want.Name, want.UID = "app", uuid.MustParse(podUID)
			want.Containers = []Container{{Name: "app", Image: "app:1"}}
			require.Equal(t, want, got)
		})
	}
}
