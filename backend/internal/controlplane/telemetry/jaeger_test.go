package telemetry

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	traceID  = "abcd123456789012abcd123456789012"
	parentID = "1234567890abcdef"
	childID  = "234567890abcdef1"
)

var caller, callee = uuid.New(), uuid.New()

func traceScope() Scope {
	s := tenant
	s.ComponentIDs = map[uuid.UUID]bool{caller: true, callee: true}
	return s
}

func traceClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	c, err := New("", "", "", server(t, handler)+"/jaeger/")
	require.NoError(t, err)
	t.Cleanup(c.http.CloseIdleConnections)
	return c
}

func span(id string, component uuid.UUID, parent string) map[string]any {
	tags := []map[string]any{{"key": "rock_component_id", "type": "string", "value": component.String()},
		{"key": "private", "value": "canary"}, {"key": "http.status_code", "type": "int64", "value": 200}}
	for key, v := range labels() {
		tags = append(tags, map[string]any{"key": key, "value": v, "type": "string"})
	}
	s := map[string]any{"traceID": traceID, "spanID": id, "tags": tags, "startTime": since.UnixMicro(), "duration": 1234, "operationName": "canary"}
	if parent != "" {
		s["references"] = []map[string]string{{"refType": "CHILD_OF", "spanID": parent, "traceID": traceID}}
	}
	return s
}

func traceBody(spans ...map[string]any) map[string]any {
	return map[string]any{"data": []any{map[string]any{"traceID": traceID, "spans": spans, "processes": "canary"}}}
}

func TestJaegerDirectCalls(t *testing.T) {
	c := traceClient(t, func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, "GET", r.Method)
		assert.Equal(t, "/jaeger/api/traces", r.URL.Path)
		q := r.URL.Query()
		assert.Equal(t, tenant.ApplicationID.String(), q.Get("service"))
		assert.Equal(t, strconv.Itoa(maxTraces), q.Get("limit"))
		assert.Equal(t, strconv.FormatInt(since.UnixMicro(), 10), q.Get("start"))
		assert.Equal(t, strconv.FormatInt(until.UnixMicro(), 10), q.Get("end"))
		var tags map[string]string
		assert.NoError(t, json.Unmarshal([]byte(q.Get("tags")), &tags))
		assert.Equal(t, labels(), tags)
		child := span(childID, callee, parentID)
		child["startTime"] = until.UnixMicro()
		link := span("1000000000000001", callee, parentID)
		link["references"].([]map[string]string)[0]["refType"] = "FOLLOWS_FROM"
		late := span("1000000000000002", callee, parentID)
		late["startTime"] = until.UnixMicro() + 1
		json.NewEncoder(w).Encode(traceBody(child, link, late, span(parentID, caller, ""),
			span("1000000000000005", caller, "1000000000000002"),
			span("1000000000000003", caller, parentID), span("1000000000000004", callee, "aaaaaaaaaaaaaaaa")))
	})
	r := c.Query(t.Context(), traceScope(), since, until, false)
	require.Equal(t, Traces{Status: StatusOK, Calls: []Call{{traceID, caller, callee, until, 1.234}}}, r.Traces)
	b, err := json.Marshal(r.Traces)
	require.NoError(t, err)
	require.JSONEq(t, fmt.Sprintf(`{"status":"ok","calls":[{"trace_id":%q,"from":%q,"to":%q,"at":%q,"duration_ms":1.234}]}`,
		traceID, caller.String(), callee.String(), until.Format(time.RFC3339)), string(b))
}

func TestJaegerFailClosed(t *testing.T) {
	for _, tc := range []string{"team_id", "application_id", "environment_id", "rock_component_id", "missing", "duplicate", "unknown", "wrong_type",
		"span_id", "wrong_trace", "cross_trace", "multiple_parents", "cycle", "negative_duration", "missing_time", "api_error"} {
		t.Run(tc, func(t *testing.T) {
			bad := span("3000000000000000", callee, parentID)
			tags := bad["tags"].([]map[string]any)
			refs := bad["references"].([]map[string]string)
			body := traceBody(span(parentID, caller, ""), span(childID, callee, parentID), bad)
			switch tc {
			case "missing":
				bad["tags"] = tags[1:]
			case "duplicate":
				bad["tags"] = append(tags, tags[0])
			case "unknown":
				tags[0]["value"] = uuid.NewString()
			case "wrong_type":
				tags[0]["type"] = "binary"
			case "span_id":
				bad["spanID"] = parentID
			case "wrong_trace":
				bad["traceID"] = "canary"
			case "cross_trace":
				refs[0]["traceID"] = "1234567890abcdef"
			case "multiple_parents":
				bad["references"] = append(refs, refs[0])
			case "cycle":
				body = traceBody(span(parentID, caller, childID), span(childID, callee, parentID))
			case "negative_duration":
				bad["duration"] = -1
			case "missing_time":
				delete(bad, "startTime")
			case "api_error":
				body["errors"] = []string{"canary"}
			default:
				for _, tag := range tags {
					if tag["key"] == tc {
						tag["value"] = "canary"
					}
				}
			}
			c := traceClient(t, func(w http.ResponseWriter, r *http.Request) { json.NewEncoder(w).Encode(body) })
			r := c.Query(t.Context(), traceScope(), since, until, false)
			require.Equal(t, Traces{Status: StatusUnavailable, Calls: []Call{}}, r.Traces)
		})
	}
}

func TestJaegerLimits(t *testing.T) {
	_, err := New("", "", "", "", "")
	require.Error(t, err)
	blocked := traceClient(t, func(http.ResponseWriter, *http.Request) { t.Error("unscoped query") })
	require.Equal(t, StatusUnavailable, blocked.Query(t.Context(), tenant, since, until, false).Traces.Status)
	require.Equal(t, StatusInvalidRequest, blocked.Query(t.Context(), traceScope(), since, since, false).Traces.Status)
	for _, b := range []string{`{"data":[]}`, `{"data":null}`, strings.Repeat("x", maxBody+1)} {
		c := traceClient(t, func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, b) })
		got := c.Query(t.Context(), traceScope(), since, until, false).Traces
		want := StatusUnavailable
		if b == `{"data":[]}` {
			want = StatusNoSamples
		}
		require.Equal(t, Traces{Status: want, Calls: []Call{}, Truncated: len(b) > maxBody}, got)
	}
	c := traceClient(t, func(w http.ResponseWriter, r *http.Request) {
		spans := []map[string]any{span(parentID, caller, "")}
		for i := 1; i <= maxCalls+1; i++ {
			child := span(fmt.Sprintf("%016x", i), callee, parentID)
			child["startTime"] = since.UnixMicro() + int64(i)
			spans = append(spans, child)
		}
		json.NewEncoder(w).Encode(traceBody(spans...))
	})
	got := c.Query(t.Context(), traceScope(), since, until, false).Traces
	require.True(t, got.Truncated)
	require.Len(t, got.Calls, maxCalls)
	require.Equal(t, since.Add((maxCalls+1)*time.Microsecond), got.Calls[0].At)
}
