package resources

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	diagnosticPolicy = `[{"team_id":"` + teamID + `","namespace":"dev","uid":"` + nsUID + `","logs":true}]`
	diagnosticPod    = `{"metadata":{"namespace":"dev","name":"api.v2","uid":"` + podUID + `","creationTimestamp":"2026-01-01T10:00:00Z"},
		"spec":{"containers":[{"name":"app"}],"initContainers":[{"name":"setup"}]},
		"status":{"phase":"Failed","containerStatuses":[{"name":"app","state":{"terminated":{"reason":"Error"}}}]}}`
	diagnosticPath = podsPath + "/api.v2"
	eventPath      = nsPath + "/events"
	metricPath     = "/apis/metrics.k8s.io/v1beta1/namespaces/dev/pods/api.v2"
	logPath        = diagnosticPath + "/log"
	eventRef       = `"metadata":{"namespace":"dev"},"involvedObject":{"namespace":"dev","name":"api.v2","uid":"` + podUID + `"}`
	sampleJSON     = `{"metadata":{"namespace":"dev","name":"api.v2"},"timestamp":"2026-01-01T10:01:00Z","window":"15s",
		"containers":[{"name":"app","usage":{"cpu":"142075n","memory":"3048Ki"}}]}`
)

func runDiagnostic(t *testing.T, r *Reader, action, container string) (Diagnostic, error) {
	t.Helper()
	return r.Diagnose(t.Context(), testTeam, "dev", "pods", "api.v2", uuid.MustParse(podUID), action, LogOptions{Container: container})
}

func TestDiagnosticScope(t *testing.T) {
	r := noRequests(t)
	uid := uuid.MustParse(podUID)
	for _, tc := range []struct {
		ns, kind, name, action, container string
		id                                uuid.UUID
		want                              error
	}{
		{"prod", "pods", "api", "events", "", uid, ErrDenied},
		{"dev", "secrets", "api", "events", "", uid, ErrKind},
		{"dev", "pods/log", "api", "metrics", "", uid, ErrKind},
		{"dev", "pods", "api", "exec", "", uid, ErrKind},
		{"dev", "jobs", "api", "logs", "app", uid, ErrKind},
		{"dev", "deployments", "api", "metrics", "", uid, ErrKind},
		{"dev", "pods", "../api", "metrics", "", uid, ErrKind},
		{"dev", "pods", "a..b", "events", "", uid, ErrKind},
		{"dev", "pods", "a?watch=true", "events", "", uid, ErrKind},
		{"dev", "pods", "api", "events", "", uuid.Nil, ErrKind},
		{"dev", "pods", "api", "logs", "", uid, ErrKind},
		{"dev", "pods", "api", "logs", "app&follow=true", uid, ErrKind},
		{"prod", "pods", "api", "logs", "app", uid, ErrDenied},
	} {
		out, err := r.Diagnose(t.Context(), testTeam, tc.ns, tc.kind, tc.name, tc.id, tc.action, LogOptions{Container: tc.container})
		require.ErrorIs(t, err, tc.want, tc)
		require.Zero(t, out)
	}
	_, err := r.Diagnose(t.Context(), uuid.MustParse(otherID), "dev", "pods", "api", uid, "events", LogOptions{})
	require.ErrorIs(t, err, ErrDenied)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = r.Diagnose(ctx, testTeam, "dev", "pods", "api", uid, "events", LogOptions{})
	require.ErrorIs(t, err, ErrUnavailable)
}

func TestDiagnosticEvents(t *testing.T) {
	for kind, group := range workloadGroups {
		t.Run(kind, func(t *testing.T) {
			var targets, pages atomic.Int32
			r := testReader(t, func(w http.ResponseWriter, req *http.Request) {
				switch req.URL.Path {
				case nsPath:
					io.WriteString(w, activeNS)
				case group + "/namespaces/dev/" + kind + "/api.v2":
					targets.Add(1)
					io.WriteString(w, diagnosticPod)
				case eventPath:
					q := url.Values{"limit": {"100"}, "fieldSelector": {"involvedObject.uid=" + podUID}}
					if pages.Add(1) == 1 {
						io.WriteString(w, `{"metadata":{"continue":"x&watch=true"},"items":[{`+eventRef+`,"message":"private","reason":"BackOff","type":"Warning","count":2,"lastTimestamp":"2026-01-02T00:00:00Z"},{`+strings.Replace(eventRef, podUID, otherID, 1)+`}]}`)
					} else {
						q.Set("continue", "x&watch=true")
						io.WriteString(w, `{"items":[{`+eventRef+`,"type":"sensitive","reason":"MySecret123","series":{"count":4,"lastObservedTime":"2026-01-02T01:02:03Z"}}]}`)
					}
					assert.Equal(t, q, req.URL.Query())
				default:
					t.Errorf("unexpected path: %s", req.URL)
				}
			})
			out, err := r.Diagnose(t.Context(), testTeam, "dev", kind, "api.v2", uuid.MustParse(podUID), "events", LogOptions{})
			require.NoError(t, err)
			require.EqualValues(t, 2, targets.Load())
			raw, err := json.Marshal(out)
			require.NoError(t, err)
			require.JSONEq(t, `{"events":[{"type":"Warning","reason":"BackOff","count":2,"at":"2026-01-02T00:00:00Z"},{"type":"Other","reason":"Other","count":4,"at":"2026-01-02T01:02:03Z"}]}`, string(raw))
		})
	}
}

func TestDiagnosticEventLimits(t *testing.T) {
	for _, tc := range []struct {
		body  string
		pages int32
		want  error
	}{
		{`{"items":[]}`, 1, nil},
		{`{"metadata":{"continue":"cursor"},"items":[]}`, 25, ErrLimit},
		{`{"items":[` + strings.Repeat(`{},`, 100) + `{}]}`, 1, ErrLimit},
		{`{}`, 1, ErrUnavailable},
	} {
		var calls atomic.Int32
		r := testReader(t, func(w http.ResponseWriter, req *http.Request) {
			switch req.URL.Path {
			case nsPath:
				io.WriteString(w, activeNS)
			case diagnosticPath:
				io.WriteString(w, diagnosticPod)
			case eventPath:
				calls.Add(1)
				io.WriteString(w, tc.body)
			default:
				t.Errorf("unexpected path: %s", req.URL)
			}
		})
		out, err := runDiagnostic(t, r, "events", "")
		require.ErrorIs(t, err, tc.want)
		require.Equal(t, tc.pages, calls.Load())
		if err == nil {
			raw, err := json.Marshal(out)
			require.NoError(t, err)
			require.JSONEq(t, `{"events":[]}`, string(raw))
		} else {
			require.Zero(t, out)
		}
	}
}

func TestDiagnosticMetrics(t *testing.T) {
	withUID := func(uid string) string {
		return strings.Replace(sampleJSON, `"namespace"`, `"uid":"`+uid+`","namespace"`, 1)
	}
	for _, tc := range []struct {
		name string
		code int
		body string
		want error
	}{
		{"metrics-server without uid", 200, sampleJSON, nil},
		{"matching uid", 200, withUID(podUID), nil},
		{"wrong uid", 200, withUID(otherID), ErrMetricsUnavailable},
		{"explicit nil uid", 200, withUID(uuid.Nil.String()), ErrMetricsUnavailable},
		{"window crosses creation", 200, strings.Replace(sampleJSON, "15s", "61s", 1), ErrMetricsUnavailable},
		{"invalid window", 200, strings.Replace(sampleJSON, "15s", "invalid", 1), ErrMetricsUnavailable},
		{"old sample", 200, strings.Replace(sampleJSON, "10:01", "09:59", 1), ErrMetricsUnavailable},
		{"no time", 200, strings.Replace(sampleJSON, "timestamp", "other", 1), ErrMetricsUnavailable},
		{"wrong pod", 200, strings.Replace(sampleJSON, "api.v2", "api", 1), ErrMetricsUnavailable},
		{"wrong ns", 200, strings.Replace(sampleJSON, "dev", "prod", 1), ErrMetricsUnavailable},
		{"wrong container", 200, strings.Replace(sampleJSON, "app", "other", 1), ErrMetricsUnavailable},
		{"missing cpu", 200, strings.Replace(sampleJSON, "cpu", "other", 1), ErrMetricsUnavailable},
		{"invalid memory", 200, strings.Replace(sampleJSON, "3048Ki", "private", 1), ErrMetricsUnavailable},
		{"no usage", 200, strings.Replace(sampleJSON, "containers", "other", 1), ErrMetricsUnavailable},
		{"not installed", 404, "private", ErrMetricsUnavailable},
		{"unavailable", 503, "private", ErrMetricsUnavailable},
		{"forbidden", 403, "private", ErrRBAC},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := testReader(t, func(w http.ResponseWriter, req *http.Request) {
				switch req.RequestURI {
				case nsPath:
					io.WriteString(w, activeNS)
				case diagnosticPath:
					io.WriteString(w, diagnosticPod)
				case metricPath:
					w.WriteHeader(tc.code)
					io.WriteString(w, tc.body)
				default:
					t.Errorf("unexpected path: %s", req.URL)
				}
			})
			out, err := runDiagnostic(t, r, "metrics", "")
			require.ErrorIs(t, err, tc.want)
			if err != nil {
				require.Zero(t, out)
				return
			}
			raw, err := json.Marshal(out)
			require.NoError(t, err)
			require.JSONEq(t, `{"metrics":[{"container":"app","cpu":"142075n","memory":"3048Ki"}],"sampled_at":"2026-01-01T10:01:00Z"}`, string(raw))
		})
	}
}

// testReader expects JSON for every request. The log subresource serves text instead.
func logReader(t *testing.T, handler http.HandlerFunc) *Reader {
	t.Helper()
	dir := t.TempDir()
	r := New(dir + "/policy")
	r.serviceAccount = dir
	writeFixture(t, r.policy, diagnosticPolicy)
	writeFixture(t, dir+"/token", "reader-only")
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		assert.Equal(t, "GET", req.Method)
		assert.Equal(t, "Bearer reader-only", req.Header.Get("Authorization"))
		if req.URL.Path == logPath {
			assert.Equal(t, "*/*", req.Header.Get("Accept"))
		}
		handler(w, req)
	}))
	t.Cleanup(s.Close)
	r.endpoint = s.URL
	writeFixture(t, dir+"/ca.crt", string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: s.Certificate().Raw})))
	return r
}

func TestDiagnosticFailedPodLogs(t *testing.T) {
	for _, container := range []string{"app", "setup"} {
		r := logReader(t, func(w http.ResponseWriter, req *http.Request) {
			switch req.URL.Path {
			case nsPath:
				io.WriteString(w, activeNS)
			case diagnosticPath:
				io.WriteString(w, diagnosticPod)
			case logPath:
				assert.Equal(t, url.Values{"container": {container}, "follow": {"false"}, "timestamps": {"true"}, "tailLines": {"200"}, "limitBytes": {"65536"}}, req.URL.Query())
				io.WriteString(w, "startup failed\npassword=private\nreader-only\nAuthorization: Bearer abc\npostgres://user:pass@db\n")
			default:
				t.Errorf("unexpected path: %s", req.URL)
			}
		})
		out, err := runDiagnostic(t, r, "logs", container)
		require.NoError(t, err)
		raw, err := json.Marshal(out)
		require.NoError(t, err)
		require.JSONEq(t, `{"logs":"startup failed\n[redacted]\n[redacted]\n[redacted]\n[redacted]","truncated":false}`, string(raw))
	}
}

func TestLogTimeFilterIsOptional(t *testing.T) {
	for _, raw := range []string{"", "tailLines=200", "previous=true"} {
		opts, err := ParseLogOptions("app", raw)
		require.NoError(t, err)
		require.Equal(t, 200, opts.tail)
		require.Zero(t, opts.since)
	}
	for _, n := range []string{"100", "4999", "5001", "999999"} {
		_, err := ParseLogOptions("app", "tailLines="+n)
		require.ErrorIs(t, err, ErrKind)
	}
}

func TestLogStreamBoundedAndRedacted(t *testing.T) {
	r := logReader(t, func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case nsPath:
			io.WriteString(w, activeNS)
		case diagnosticPath:
			io.WriteString(w, diagnosticPod)
		case logPath:
			assert.Equal(t, url.Values{"container": {"app"}, "follow": {"true"}, "timestamps": {"true"}, "tailLines": {"5000"}}, req.URL.Query())
			io.WriteString(w, "discard\n"+strings.Repeat("line\n", 4998)+"password=private\nreader-only\n")
		}
	})
	opts, err := ParseLogOptions("app", "tailLines=5000")
	require.NoError(t, err)
	var got *DiagnosticLog
	opts.Stream = func(batch *DiagnosticLog) error { got = batch; return nil }
	_, err = r.Diagnose(t.Context(), testTeam, "dev", "pods", "api.v2", uuid.MustParse(podUID), "logs", opts)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.True(t, got.Truncated)
	require.Equal(t, strings.Repeat("line\n", 4998)+"[redacted]\n[redacted]", got.Logs)
	opts.previous = true
	_, err = r.Diagnose(t.Context(), testTeam, "dev", "pods", "api.v2", uuid.MustParse(podUID), "logs", opts)
	require.ErrorIs(t, err, ErrKind)
}

func TestPreviousLogOptions(t *testing.T) {
	opts, err := ParseLogOptions("app", "previous=true&tailLines=2000&sinceSeconds=3600")
	require.NoError(t, err)
	r := logReader(t, func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case nsPath:
			io.WriteString(w, activeNS)
		case diagnosticPath:
			io.WriteString(w, diagnosticPod)
		case logPath:
			assert.Equal(t, url.Values{"container": {"app"}, "follow": {"false"}, "timestamps": {"true"}, "tailLines": {"2000"}, "sinceSeconds": {"3600"}, "limitBytes": {"524288"}, "previous": {"true"}}, req.URL.Query())
			io.WriteString(w, strings.Repeat("old\n", 2001)+"password=private\n")
		}
	})
	out, err := r.Diagnose(t.Context(), testTeam, "dev", "pods", "api.v2", uuid.MustParse(podUID), "logs", opts)
	require.NoError(t, err)
	require.True(t, out.Truncated)
	require.Equal(t, strings.Repeat("old\n", 1999)+"[redacted]", out.Logs)
}

func TestDiagnosticMissingPreviousLogs(t *testing.T) {
	for _, code := range []int{200, 400} {
		r := logReader(t, func(w http.ResponseWriter, req *http.Request) {
			switch req.URL.Path {
			case nsPath:
				io.WriteString(w, activeNS)
			case diagnosticPath:
				io.WriteString(w, diagnosticPod)
			case logPath:
				w.WriteHeader(code)
				io.WriteString(w, "unable to retrieve container logs for containerd://private")
			}
		})
		opts, err := ParseLogOptions("app", "previous=true")
		require.NoError(t, err)
		out, err := r.Diagnose(t.Context(), testTeam, "dev", "pods", "api.v2", uuid.MustParse(podUID), "logs", opts)
		require.ErrorIs(t, err, ErrPreviousLog)
		require.Zero(t, out)
	}
}

func TestDiagnosticDiscardLogs(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		changeAt, replacement string
		status                int
		want                  error
		read                  bool
	}{
		{"pre pod", diagnosticPath, strings.Replace(diagnosticPod, podUID, otherID, 1), 0, ErrChanged, false},
		{"container", diagnosticPath, strings.ReplaceAll(diagnosticPod, "app", "other"), 0, ErrChanged, false},
		{"post pod", diagnosticPath, strings.Replace(diagnosticPod, podUID, otherID, 1), 0, ErrChanged, true},
		{"pod deleting", diagnosticPath, strings.Replace(diagnosticPod, `"uid"`, `"deletionTimestamp":"2026-01-02T00:00:00Z","uid"`, 1), 0, ErrChanged, true},
		{"post ns", nsPath, strings.Replace(activeNS, nsUID, otherID, 1), 0, ErrChanged, true},
		{"revoked before", "policy", `[]`, 0, ErrDenied, false},
		{"revoked", "policy", `[]`, 0, ErrDenied, true},
		{"unauthenticated", "", "", 401, ErrRBAC, true},
		{"denied", "", "", 403, ErrLogRBAC, true},
		{"gone", "", "", 404, ErrChanged, true},
		{"redirect", "", "", 307, ErrUnavailable, true},
		{"failed", "", "", 500, ErrUnavailable, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var read atomic.Bool
			mux := http.NewServeMux()
			r := logReader(t, mux.ServeHTTP)
			writeFixture(t, r.policy+".next", tc.replacement)
			mux.HandleFunc("/", func(w http.ResponseWriter, req *http.Request) {
				path := req.URL.Path
				if tc.changeAt == "policy" && ((!tc.read && path == diagnosticPath) || (tc.read && path == logPath)) {
					assert.NoError(t, os.Rename(r.policy+".next", r.policy))
				}
				if path == tc.changeAt && read.Load() == tc.read {
					io.WriteString(w, tc.replacement)
					return
				}
				switch path {
				case nsPath:
					io.WriteString(w, activeNS)
				case diagnosticPath:
					io.WriteString(w, diagnosticPod)
				case logPath:
					read.Store(true)
					if tc.status != 0 {
						w.Header().Set("Location", "/private")
						w.WriteHeader(tc.status)
					}
					io.WriteString(w, "private")
				default:
					t.Errorf("unexpected path: %s", req.URL)
				}
			})
			out, err := runDiagnostic(t, r, "logs", "app")
			require.ErrorIs(t, err, tc.want)
			require.NotContains(t, err.Error(), "private")
			require.Zero(t, out)
			require.Equal(t, tc.read, read.Load())
		})
	}
}

func TestDiagnosticLogOversizeResponse(t *testing.T) {
	r := logReader(t, func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case nsPath:
			io.WriteString(w, activeNS)
		case diagnosticPath:
			io.WriteString(w, diagnosticPod)
		case logPath:
			io.WriteString(w, "first\n"+strings.Repeat("x", logBytes)+"\nprivate\n")
		default:
			t.Errorf("unexpected path: %s", req.URL)
		}
	})
	out, err := runDiagnostic(t, r, "logs", "app")
	require.NoError(t, err)
	require.True(t, out.Truncated)
	require.Equal(t, "first", out.Logs)
}

func TestDiagnosticLogBounds(t *testing.T) {
	for _, tc := range []struct {
		raw, want string
		truncated bool
	}{
		{"", "", false},
		{"-----BEGIN RSA PRIVATE KEY-----\nprivate", "[redacted]", false},
		{"old\n" + strings.Repeat("ok\n", logLines), strings.Repeat("ok\n", logLines-1) + "ok", true},
		{"ok\n" + strings.Repeat("x", logBytes-3), "ok", true},
		{strings.Repeat("x", logBytes-12) + "\ntoken\nabc\n", "[redacted]\nabc", true},
	} {
		out := redactLogs([]byte(tc.raw), []byte("reader-only"), logLines, logBytes)
		require.Equal(t, tc.want, out.Logs)
		require.Equal(t, tc.truncated, out.Truncated)
	}
}
