package telemetry

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func results(w http.ResponseWriter, kind string, rows ...any) {
	if rows == nil {
		rows = []any{}
	}
	json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": map[string]any{"resultType": kind, "result": rows}})
}

func line(at time.Time, text string) []any {
	return []any{strconv.FormatInt(at.UnixNano(), 10), text}
}

func event(id string, start, end time.Time) remoteAlert {
	a := remoteAlert{Labels: labels(), Fingerprint: id, StartsAt: start, EndsAt: end, UpdatedAt: start}
	a.Labels["alertname"] = "HighCPU"
	a.Labels["severity"] = "warning"
	a.Status.State = "active"
	return a
}

func TestScopedQueries(t *testing.T) {
	want := []string{`team_id="` + tenant.TeamID.String() + `"`, `application_id="` + tenant.ApplicationID.String() + `"`, `environment_id="` + tenant.EnvironmentID.String() + `"`}
	selector := strings.Join(want, ",")
	var calls atomic.Int32
	base := server(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		assert.Equal(t, "GET", r.Method)
		assert.Empty(t, r.Header.Get("Authorization"))
		assert.Empty(t, r.Header.Get("Cookie"))
		params := r.URL.Query()
		q := params.Get("query")
		switch r.URL.Path {
		case "/prom/api/v1/query_range":
			assert.Equal(t, "60", params.Get("step"))
			assert.Equal(t, since.Add(time.Minute).Format(time.RFC3339), params.Get("start"))
			assert.Equal(t, until.Format(time.RFC3339), params.Get("end"))
			assert.Contains(t, q, "sum by (team_id,application_id,environment_id")
			assert.Positive(t, strings.Count(q, "{"))
			assert.Equal(t, strings.Count(q, "{"), strings.Count(q, "{"+selector))
			var v string
			switch {
			case strings.Contains(q, "rate(container_cpu_usage_seconds_total"):
				v = "0.25"
			case strings.Contains(q, "container_memory_working_set_bytes"):
				v = "1048576"
			case strings.Contains(q, `status=~"[23][0-9][0-9]"`):
				assert.Contains(t, q, "> 0")
				v = "0.8"
			case strings.Contains(q, "increase(http_requests_total"):
				v = "10"
			case strings.Contains(q, "histogram_quantile(0.95,"):
				assert.Contains(t, q, ",le)(rate(http_request_duration_seconds_bucket")
				v = "0.055"
			default:
				t.Errorf("unexpected metric: %s", q)
			}
			results(w, "matrix", matrixSeries{labels(), [][]any{{since.Unix() - 1, "99"}, {until.Unix() - 60, "NaN"}, {until.Unix(), v}}})
		case "/logs/loki/api/v1/query_range":
			assert.Equal(t, "{"+selector+"}", q)
			assert.Equal(t, strconv.FormatInt(since.UnixNano(), 10), params.Get("start"))
			assert.Equal(t, strconv.FormatInt(until.UnixNano(), 10), params.Get("end"))
			assert.Equal(t, "201", params.Get("limit"))
			assert.Equal(t, "backward", params.Get("direction"))
			results(w, "streams", stream{labels(), [][]any{line(since, "start"), line(since.Add(-1), "canary")}},
				stream{labels(), [][]any{line(until.Add(1), "canary"), append(line(until.Add(-1), "last"), map[string]string{"other": "canary"})}})
		case "/am/api/v2/alerts":
			assert.ElementsMatch(t, want, params["filter"])
			old := event("abc", since.Add(-time.Hour), until.Add(time.Hour))
			update := event("abc", old.StartsAt, until)
			update.Status.State = "suppressed"
			update.UpdatedAt = since
			json.NewEncoder(w).Encode([]remoteAlert{update, old, event("def", until, time.Time{}), event("past", since.Add(-time.Hour), since.Add(-1)), event("future", until.Add(1), time.Time{})})
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	})
	zone := time.FixedZone("offset", 3600)
	r := client(t, base+"/prom/", base+"/logs", base+"/am").Query(t.Context(), tenant, since.In(zone), until.In(zone), true)
	require.EqualValues(t, 7, calls.Load())
	require.Equal(t, since, r.Start)
	require.Equal(t, until, r.End)
	require.False(t, r.CollectedAt.IsZero())
	for i, expected := range []float64{0.25, 1048576, 10, 0.8, 0.055} {
		m := r.Metrics[i]
		require.Equal(t, []string{"cpu/cores", "memory/bytes", "requests/count", "success_rate/ratio", "p95/seconds"}[i], m.Name+"/"+m.Unit)
		require.Equal(t, "prometheus", m.Source)
		require.Equal(t, StatusOK, m.Status)
		require.Equal(t, []Sample{{until, expected}}, m.Samples)
	}
	require.Equal(t, Logs{Source: "loki", Status: StatusOK, Lines: []LogLine{{until.Add(-1), "last"}, {since, "start"}}}, r.Logs)
	require.Equal(t, StatusOK, r.Alerts.Status)
	require.Equal(t, []Alert{
		{Fingerprint: "def", Name: "HighCPU", Severity: "warning", State: "active", Source: "alertmanager", StartsAt: until},
		{Fingerprint: "abc", Name: "HighCPU", Severity: "warning", State: "suppressed", Source: "alertmanager", StartsAt: since.Add(-time.Hour), EndsAt: &until},
	}, r.Alerts.Items)
}

func TestRejectForeignOrMissingLabels(t *testing.T) {
	for key := range labels() {
		for _, missing := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/missing=%t", key, missing), func(t *testing.T) {
				bad := labels()
				bad[key] = "wrong"
				if missing {
					delete(bad, key)
				}
				base := server(t, func(w http.ResponseWriter, r *http.Request) {
					switch r.URL.Path {
					case "/api/v1/query_range":
						results(w, "matrix", matrixSeries{bad, [][]any{{until.Unix(), "1"}}})
					case "/loki/api/v1/query_range":
						results(w, "streams", stream{labels(), [][]any{line(until, "allowed")}}, stream{bad, [][]any{line(until, "canary")}})
					case "/api/v2/alerts":
						a := event("bad", since, until)
						for k := range labels() {
							delete(a.Labels, k)
						}
						for k, v := range bad {
							a.Labels[k] = v
						}
						json.NewEncoder(w).Encode([]remoteAlert{event("good", since, until), a})
					}
				})
				checkStatus(t, client(t, base, base, base).Query(t.Context(), tenant, since, until, true), StatusUnavailable)
			})
		}
	}
}

func TestEmptyAndInvalidData(t *testing.T) {
	for _, invalid := range []bool{false, true} {
		base := server(t, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/api/v1/query_range":
				if invalid {
					results(w, "matrix", matrixSeries{labels(), [][]any{{until.Unix(), "not-a-number"}}})
				} else {
					results(w, "matrix")
				}
			case "/loki/api/v1/query_range":
				if invalid {
					results(w, "streams", stream{labels(), [][]any{{"invalid", "line"}}})
				} else {
					results(w, "streams")
				}
			case "/api/v2/alerts":
				if invalid {
					json.NewEncoder(w).Encode([]remoteAlert{event("bad", until, since)})
				} else {
					fmt.Fprint(w, "[]")
				}
			}
		})
		want := StatusNoSamples
		if invalid {
			want = StatusUnavailable
		}
		checkStatus(t, client(t, base, base, base).Query(t.Context(), tenant, since, until, true), want)
	}
}

func TestNoTrafficAndRequestFailure(t *testing.T) {
	for _, tc := range []struct{ value, status string }{{"0", StatusNoSamples}, {"NaN", StatusNoSamples}, {"+Inf", StatusNoSamples}, {"error", StatusUnavailable}} {
		base := server(t, func(w http.ResponseWriter, r *http.Request) {
			q := r.URL.Query().Get("query")
			value := "1"
			if strings.Contains(q, "http_requests_total") && !strings.Contains(q, "status=") {
				if tc.value == "error" {
					w.WriteHeader(503)
					return
				}
				value = tc.value
			}
			results(w, "matrix", matrixSeries{labels(), [][]any{{until.Unix(), value}}})
		})
		r := client(t, base, "", "").Query(t.Context(), tenant, since, until, false)
		require.Equal(t, StatusOK, r.Metrics[0].Status)
		for _, m := range r.Metrics[3:] {
			require.Equal(t, tc.status, m.Status)
			require.Empty(t, m.Samples)
		}
	}
}

func TestRedactionAndMetadata(t *testing.T) {
	base := server(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v2/alerts" {
			a := event("abc", since, until)
			a.Labels["severity"] = "token=canary"
			a.Labels["instance"] = "canary"
			json.NewEncoder(w).Encode([]any{struct {
				remoteAlert
				Annotations map[string]string `json:"annotations"`
			}{a, map[string]string{"description": "canary"}}})
			return
		}
		results(w, "streams", stream{labels(), [][]any{
			line(since, "Authorization: Bearer canary"), line(since, `{"password":"canary"}`),
			line(since, "https://user:canary@example.org/"), line(since, "set-cookie: session=canary"),
			line(since, "API_KEY=canary"), line(since, "trace\nsecret: canary"),
		}}, stream{labels(), [][]any{line(since, "canary"), line(since, "-----END RSA PRIVATE KEY-----")}})
	})
	r := client(t, "", base, base).Query(t.Context(), tenant, since, until, true)
	require.Equal(t, StatusOK, r.Logs.Status)
	require.Len(t, r.Logs.Lines, 8)
	for _, l := range r.Logs.Lines {
		require.Equal(t, "[redacted]", l.Text)
	}
	require.Len(t, r.Alerts.Items, 1)
	require.Equal(t, "[redacted]", r.Alerts.Items[0].Severity)
	b, err := json.Marshal(r)
	require.NoError(t, err)
	require.NotContains(t, string(b), "canary")
}

func TestLimits(t *testing.T) {
	base := server(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/query_range":
			assert.Equal(t, "720", r.URL.Query().Get("step"))
			var samples [][]any
			for i := 0; i <= maxSamples; i++ {
				samples = append(samples, []any{since.Unix() + int64(i), "1"})
			}
			results(w, "matrix", matrixSeries{labels(), samples})
		case "/loki/api/v1/query_range":
			var lines [][]any
			for i := 0; i <= maxLines; i++ {
				lines = append(lines, line(since.Add(time.Duration(i)), "ok"))
			}
			results(w, "streams", stream{labels(), lines})
		case "/api/v2/alerts":
			var alerts []remoteAlert
			for i := 0; i <= maxAlerts; i++ {
				alerts = append(alerts, event(strconv.Itoa(i), since.Add(time.Duration(i)), until))
			}
			json.NewEncoder(w).Encode(alerts)
		}
	})
	r := client(t, base, base, base).Query(t.Context(), tenant, since, since.Add(MaxWindow), true)
	for _, m := range r.Metrics {
		require.True(t, m.Truncated)
		require.Len(t, m.Samples, maxSamples)
	}
	require.True(t, r.Logs.Truncated)
	require.Len(t, r.Logs.Lines, maxLines)
	require.Equal(t, since.Add(maxLines), r.Logs.Lines[0].At)
	require.True(t, r.Alerts.Truncated)
	require.Len(t, r.Alerts.Items, maxAlerts)
	require.Equal(t, since.Add(maxAlerts), r.Alerts.Items[0].StartsAt)
}

func TestLogByteBudgetAcrossStreams(t *testing.T) {
	base := server(t, func(w http.ResponseWriter, r *http.Request) {
		results(w, "streams", stream{labels(), [][]any{line(since, "older"), line(since.Add(1), "a\u4e2d")}},
			stream{labels(), [][]any{line(until, strings.Repeat("x", maxLogBytes-2))}})
	})
	r := client(t, "", base, "").Query(t.Context(), tenant, since, until, true)
	require.True(t, r.Logs.Truncated)
	require.Len(t, r.Logs.Lines, 2)
	require.True(t, utf8.ValidString(r.Logs.Lines[1].Text))
	require.Equal(t, "a", r.Logs.Lines[1].Text)
}

func TestWarningsAreNotEmptySuccess(t *testing.T) {
	base := server(t, func(w http.ResponseWriter, r *http.Request) {
		kind := "matrix"
		if strings.HasPrefix(r.URL.Path, "/loki/") {
			kind = "streams"
		}
		fmt.Fprintf(w, `{"status":"success","warnings":["partial"],"data":{"resultType":%q,"result":[]}}`, kind)
	})
	r := client(t, base, base, "").Query(t.Context(), tenant, since, until, true)
	require.True(t, r.Logs.Truncated)
	require.Equal(t, StatusUnavailable, r.Logs.Status)
	for _, m := range r.Metrics {
		require.True(t, m.Truncated)
		require.Equal(t, StatusUnavailable, m.Status)
	}
}
