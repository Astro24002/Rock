package resources

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	eventUID = "b80b71f2-7abc-40b0-aad7-08063fedfd51"
	podRef   = `"involvedObject":{"namespace":"dev","apiVersion":"v1","kind":"Pod","name":"api.v2","uid":"` + podUID + `"}`
	podEvent = `{"metadata":{"namespace":"dev","uid":"` + eventUID + `"},` + podRef + `}`
)

func TestListEvents(t *testing.T) {
	const cursor = "next+/=&watch=true"
	var calls atomic.Int32
	r := testReader(t, func(w http.ResponseWriter, req *http.Request) {
		assert.Equal(t, "Bearer reader-only", req.Header.Get("Authorization"))
		switch calls.Add(1) {
		case 1, 4:
			assert.Equal(t, nsPath, req.RequestURI)
			io.WriteString(w, activeNS)
		case 2:
			assert.Equal(t, eventPath+"?includeObject=Object&limit=100", req.RequestURI)
			io.WriteString(w, `{"metadata":{"continue":"`+cursor+`"},"items":[`+podEvent+`,
				{"metadata":{"namespace":"dev","uid":"`+otherID+`","annotations":{"private":"key"}},`+podRef+`,
				"message":"Bearer reader-only password=private","source":{"host":"private"},"type":"private","reason":"private",
				"count":-1,"lastTimestamp":"2026-01-02T00:00:00Z","eventTime":"2026-01-03T00:00:00Z"}]}`)
		case 3:
			assert.Equal(t, eventPath, req.URL.Path)
			assert.Equal(t, url.Values{"limit": {"100"}, "includeObject": {"Object"}, "continue": {cursor}}, req.URL.Query())
			io.WriteString(w, `{"items":[
				{"metadata":{"namespace":"dev","uid":"`+teamID+`"},`+podRef+`,"type":"Normal","reason":"Started",
				"count":4,"series":{"count":2},"eventTime":"2026-01-02T08:00:00+08:00","firstTimestamp":"2026-01-01T00:00:00Z"},
				{"metadata":{"namespace":"dev","uid":"`+nsUID+`"},
				"involvedObject":{"namespace":"dev","apiVersion":"apps/v1","kind":"ReplicaSet","name":"api-abc","uid":"`+otherID+`"},
				"type":"Warning","reason":"FailedCreate","count":1,"lastTimestamp":"2026-01-01T00:00:00Z",
				"series":{"count":5,"lastObservedTime":"2026-01-02T00:00:00.123Z"}}]}`)
		default:
			t.Errorf("unexpected request %s", req.URL)
		}
	})
	items, err := r.ListEvents(t.Context(), testTeam, "dev")
	require.NoError(t, err)
	require.EqualValues(t, 4, calls.Load())
	raw, err := json.Marshal(items)
	require.NoError(t, err)
	require.JSONEq(t, `[
		{"uid":"`+nsUID+`","at":"2026-01-02T00:00:00.123Z","type":"Warning","reason":"FailedCreate","count":5,
		 "object":{"kind":"replicasets","name":"api-abc","uid":"`+otherID+`"}},
		{"uid":"`+teamID+`","at":"2026-01-02T00:00:00Z","type":"Normal","reason":"Started","count":4,
		 "object":{"kind":"pods","name":"api.v2","uid":"`+podUID+`"}},
		{"uid":"`+otherID+`","at":"2026-01-02T00:00:00Z","type":"Other","reason":"Other","count":1,
		 "object":{"kind":"pods","name":"api.v2","uid":"`+podUID+`"}},
		{"uid":"`+eventUID+`","at":"","type":"Other","reason":"Other","count":1,
		 "object":{"kind":"pods","name":"api.v2","uid":"`+podUID+`"}}]`, string(raw))
}

func TestEventObjectKinds(t *testing.T) {
	for _, tc := range []struct{ version, kind, path string }{
		{"v1", "Pod", "pods"}, {"apps/v1", "Deployment", "deployments"},
		{"apps/v1", "ReplicaSet", "replicasets"}, {"apps/v1", "StatefulSet", "statefulsets"},
		{"apps/v1", "DaemonSet", "daemonsets"}, {"batch/v1", "Job", "jobs"},
		{"batch/v1", "CronJob", "cronjobs"}, {"v1", "Service", "services"},
		{"networking.k8s.io/v1", "Ingress", "ingresses"}, {"v1", "ConfigMap", "configmaps"},
		{"v1", "PersistentVolumeClaim", "persistentvolumeclaims"},
	} {
		var e eventRecord
		require.NoError(t, json.Unmarshal([]byte(podEvent), &e))
		e.InvolvedObject.APIVersion, e.InvolvedObject.Kind, e.InvolvedObject.Name = tc.version, tc.kind, "api"
		item, ok := e.project()
		require.True(t, ok, tc.kind)
		require.Equal(t, tc.path, item.Object.Kind)
		e.InvolvedObject.APIVersion = "other.example/v1"
		_, ok = e.project()
		require.False(t, ok, tc.kind)
	}
}

func TestEventTimeFallback(t *testing.T) {
	var e eventRecord
	require.NoError(t, json.Unmarshal([]byte(`{
		"firstTimestamp":"2026-01-01T10:00:00Z",
		"metadata":{"creationTimestamp":"2026-01-01T11:00:00Z"}
	}`), &e))
	item, _ := e.summary()
	require.Equal(t, "2026-01-01T10:00:00Z", item.At)
	e.FirstTimestamp = time.Time{}
	item, _ = e.summary()
	require.Equal(t, "2026-01-01T11:00:00Z", item.At)
}

func TestListEventsFiltersInvalidReferences(t *testing.T) {
	bad := []string{`{}`, strings.Replace(podEvent, "dev", "prod", 1),
		strings.Replace(podEvent, podRef, strings.Replace(podRef, "dev", "prod", 1), 1)}
	for _, tc := range []struct{ from, to string }{
		{"Pod", "Secret"}, {"Pod", "Node"}, {"Pod", "pods"}, {"Pod", "Event"}, {"Pod", "Service"},
		{"v1", "apps/v1"}, {"v1", ""}, {"api.v2", ""}, {"api.v2", "../prod"}, {"api.v2", "a..b"},
		{"api.v2", strings.Repeat("x", 254)}, {"api.v2", "private text"},
		{podUID, "bad"}, {podUID, ""}, {podUID, uuid.Nil.String()}, {podUID, strings.ReplaceAll(podUID, "-", "")},
		{eventUID, "bad"}, {eventUID, ""}, {eventUID, uuid.Nil.String()},
	} {
		bad = append(bad, strings.Replace(podEvent, tc.from, tc.to, 1))
	}
	for _, extra := range []string{"", "," + podEvent} {
		r := testReader(t, func(w http.ResponseWriter, req *http.Request) {
			if req.URL.Path == nsPath {
				io.WriteString(w, activeNS)
				return
			}
			assert.Equal(t, eventPath, req.URL.Path)
			io.WriteString(w, `{"items":[`+strings.Join(bad, ",")+extra+`]}`)
		})
		writeFixture(t, r.policy, strings.Replace(policyJSON, `}`, `,"secret_metadata":true}`, 1))
		items, err := r.ListEvents(t.Context(), testTeam, "dev")
		require.NoError(t, err)
		if extra == "" {
			require.Equal(t, []Event{}, items)
		} else {
			require.Len(t, items, 1)
			require.Equal(t, "pods", items[0].Object.Kind)
		}
	}
}

func TestListEventsScope(t *testing.T) {
	r := noRequests(t)
	_, err := r.ListEvents(t.Context(), uuid.MustParse(otherID), "dev")
	require.ErrorIs(t, err, ErrDenied)
	_, err = r.ListEvents(t.Context(), testTeam, "prod")
	require.ErrorIs(t, err, ErrDenied)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = r.ListEvents(ctx, testTeam, "dev")
	require.ErrorIs(t, err, ErrUnavailable)

	replaced := strings.Replace(activeNS, nsUID, otherID, 1)
	for _, tc := range []struct {
		name, before, after, policy string
		want                        error
		pages                       int32
	}{
		{"replaced before", replaced, activeNS, policyJSON, ErrChanged, 0},
		{"replaced during", activeNS, replaced, policyJSON, ErrChanged, 2},
		{"inactive", activeNS, strings.Replace(activeNS, "Active", "Terminating", 1), policyJSON, ErrChanged, 2},
		{"revoked", activeNS, activeNS, `[]`, ErrDenied, 2},
		{"reassigned", activeNS, activeNS, strings.Replace(policyJSON, teamID, otherID, 1), ErrDenied, 2},
		{"grant UID changed", activeNS, activeNS, strings.Replace(policyJSON, nsUID, otherID, 1), ErrDenied, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var pages atomic.Int32
			mux := http.NewServeMux()
			r := testReader(t, mux.ServeHTTP)
			writeFixture(t, r.policy+".next", tc.policy)
			mux.HandleFunc(nsPath, func(w http.ResponseWriter, _ *http.Request) {
				if pages.Load() == 0 {
					io.WriteString(w, tc.before)
				} else {
					io.WriteString(w, tc.after)
				}
			})
			mux.HandleFunc(eventPath, func(w http.ResponseWriter, _ *http.Request) {
				if pages.Add(1) == 1 {
					io.WriteString(w, `{"metadata":{"continue":"next"},"items":[`+podEvent+`]}`)
					return
				}
				assert.NoError(t, os.Rename(r.policy+".next", r.policy))
				io.WriteString(w, `{"items":[]}`)
			})
			items, err := r.ListEvents(t.Context(), testTeam, "dev")
			require.ErrorIs(t, err, tc.want)
			require.Nil(t, items)
			require.Equal(t, tc.pages, pages.Load())
		})
	}
}

func TestListEventsDiscardsPartialResults(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		pages  int32
		want   error
	}{
		{"unauthorized", 401, "private", 2, ErrRBAC}, {"forbidden", 403, "private", 2, ErrRBAC},
		{"gone", 410, "private", 2, ErrChanged}, {"unavailable", 503, "private", 2, ErrUnavailable},
		{"missing items", 200, `{}`, 2, ErrUnavailable},
		{"page size", 200, `{"items":[` + strings.Repeat(`{},`, 100) + `{}]}`, 2, ErrLimit},
		{"bytes", 200, `{"items":[]}` + strings.Repeat(" ", 8<<20), 2, ErrLimit},
		{"cursor", 200, `{"metadata":{"continue":"` + strings.Repeat("x", 4097) + `"},"items":[]}`, 2, ErrLimit},
		{"pages", 200, `{"metadata":{"continue":"next"},"items":[]}`, 25, ErrLimit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var pages atomic.Int32
			r := testReader(t, func(w http.ResponseWriter, req *http.Request) {
				if req.URL.Path == nsPath {
					io.WriteString(w, activeNS)
					return
				}
				assert.Equal(t, eventPath, req.URL.Path)
				if pages.Add(1) == 1 {
					io.WriteString(w, `{"metadata":{"continue":"next"},"items":[`+podEvent+`]}`)
					return
				}
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			})
			items, err := r.ListEvents(t.Context(), testTeam, "dev")
			require.ErrorIs(t, err, tc.want)
			require.Nil(t, items)
			require.Equal(t, tc.pages, pages.Load())
		})
	}
}
