package telemetry

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

var (
	tenant = Scope{TeamID: uuid.New(), ApplicationID: uuid.New(), EnvironmentID: uuid.New()}
	since  = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	until  = since.Add(time.Hour)
)

func labels() map[string]string {
	return map[string]string{"team_id": tenant.TeamID.String(), "application_id": tenant.ApplicationID.String(), "environment_id": tenant.EnvironmentID.String()}
}

func server(t *testing.T, handler http.HandlerFunc) string {
	t.Helper()
	s := httptest.NewServer(handler)
	t.Cleanup(s.Close)
	return s.URL
}

func client(t *testing.T, prom, loki, am string) *Client {
	t.Helper()
	c, err := New(prom, loki, am)
	require.NoError(t, err)
	t.Cleanup(c.http.CloseIdleConnections)
	return c
}

func checkStatus(t *testing.T, r Result, want string) {
	t.Helper()
	require.Len(t, r.Metrics, 5)
	for _, m := range r.Metrics {
		require.Equal(t, want, m.Status, m.Name)
		require.Equal(t, []Sample{}, m.Samples)
	}
	require.Equal(t, want, r.Logs.Status)
	require.Equal(t, []LogLine{}, r.Logs.Lines)
	require.Equal(t, want, r.Alerts.Status)
	require.Equal(t, []Alert{}, r.Alerts.Items)
}

func TestEndpointPolicy(t *testing.T) {
	for _, base := range []string{"https://metrics.example/prefix/", "http://127.0.0.1:9090", "http://[::1]", "http://localhost"} {
		client(t, base, base, base)
	}
	for _, bad := range []string{
		"http://metrics.example", "http://localhost.example", "http://0.0.0.0", "http://[::]", "http://10.0.0.1", "http://127.0.0.1.example",
		"https://name:canary@example.org", "http://@localhost", "https://example.org/?canary", "https://example.org?", "https://example.org/#canary",
		"https://example.org/../admin", "https://example.org/%2e%2e/admin", "https://example.org:65536", "https://example.org:0", "https:///api", "file:///etc", " ",
		"http://[localhost]", "https://[not-an-ip]", "https://bad..host", "http://::1:9090",
	} {
		for _, cfg := range [][4]string{{bad, "", "", ""}, {"", bad, "", ""}, {"", "", bad, ""}, {"", "", "", bad}} {
			c, err := New(cfg[0], cfg[1], cfg[2], cfg[3])
			require.Error(t, err, bad)
			require.Nil(t, c)
			require.NotContains(t, err.Error(), "canary")
		}
	}
}

func TestNoNetwork(t *testing.T) {
	ctx := t.Context()
	disabled := client(t, "", "", "").Query(ctx, tenant, since, until, true)
	checkStatus(t, disabled, StatusDisabled)
	raw, err := json.Marshal(disabled)
	require.NoError(t, err)
	for _, field := range []string{`"step_seconds":60`, `"collected_at":`, `"samples":[]`, `"items":[]`, `"lines":[]`, `"traces":{"status":"disabled","calls":[]}`} {
		require.Contains(t, string(raw), field)
	}
	base := server(t, func(http.ResponseWriter, *http.Request) { t.Error("unexpected network read") })
	c := client(t, base, base, base)
	for _, s := range []Scope{{TeamID: tenant.TeamID, ApplicationID: tenant.ApplicationID}, {ApplicationID: tenant.ApplicationID, EnvironmentID: tenant.EnvironmentID}, {TeamID: tenant.TeamID, EnvironmentID: tenant.EnvironmentID}} {
		checkStatus(t, c.Query(ctx, s, since, until, true), StatusInvalidRequest)
	}
	for _, end := range []time.Time{since, since.Add(-time.Second), since.Add(MaxWindow + 1)} {
		checkStatus(t, c.Query(ctx, tenant, since, end, true), StatusInvalidRequest)
	}
	r := client(t, "", base, "").Query(ctx, tenant, since, until, false)
	require.Equal(t, StatusNotRequested, r.Logs.Status)
}

func TestRemoteFailures(t *testing.T) {
	target := server(t, func(http.ResponseWriter, *http.Request) { t.Error("followed redirect") })
	for _, tc := range []struct {
		name string
		code int
		body string
	}{
		{"redirect", 307, "canary"}, {"unauthorized", 401, "canary"}, {"unavailable", 503, "canary"},
		{"partial", 206, "[]"}, {"broken_json", 200, `{"canary":`}, {"trailing", 200, `[] false`},
		{"null", 200, `null`}, {"missing_result", 200, `{"status":"success","data":{}}`},
		{"api_error", 200, `{"status":"error","error":"canary"}`}, {"oversize", 200, strings.Repeat("x", maxBody+1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := server(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Location", target)
				w.WriteHeader(tc.code)
				fmt.Fprint(w, tc.body)
			})
			r := client(t, base, base, base).Query(t.Context(), tenant, since, until, true)
			checkStatus(t, r, StatusUnavailable)
			require.Equal(t, tc.name == "oversize", r.Metrics[0].Truncated && r.Logs.Truncated && r.Alerts.Truncated)
			raw, err := json.Marshal(r)
			require.NoError(t, err)
			require.NotContains(t, string(raw), "canary")
		})
	}
}

func TestCancellationAndSourceIsolation(t *testing.T) {
	var called atomic.Bool
	slow := server(t, func(w http.ResponseWriter, r *http.Request) {
		called.Store(true)
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
			t.Error("in-flight request not canceled")
		}
	})
	ok := server(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `[]`) })
	c := client(t, "", slow, ok)
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	r := c.Query(ctx, tenant, since, until, true)
	require.True(t, called.Load())
	require.ErrorIs(t, ctx.Err(), context.DeadlineExceeded)
	require.Equal(t, StatusUnavailable, r.Logs.Status)
	require.Equal(t, StatusNoSamples, r.Alerts.Status)
	require.Equal(t, StatusDisabled, r.Metrics[0].Status)
}

func TestUntrustedTLSAndDisconnect(t *testing.T) {
	s := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("accepted untrusted certificate") }))
	defer s.Close()
	c := client(t, "", "", s.URL)
	require.Equal(t, StatusUnavailable, c.Query(t.Context(), tenant, since, until, false).Alerts.Status)
	s.Close()
	checkStatus(t, client(t, s.URL, s.URL, s.URL).Query(t.Context(), tenant, since, until, true), StatusUnavailable)
}
