package telemetry

import (
	"context"
	"encoding/json"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	maxTraces = 20
	maxCalls  = 100
)

type Traces struct {
	Status    string `json:"status"`
	Calls     []Call `json:"calls"`
	Truncated bool   `json:"truncated,omitempty"`
}

type Call struct {
	TraceID    string    `json:"trace_id"`
	From       uuid.UUID `json:"from"`
	To         uuid.UUID `json:"to"`
	At         time.Time `json:"at"`
	DurationMS float64   `json:"duration_ms"`
}

type jaegerTrace struct {
	TraceID  string       `json:"traceID"`
	Spans    []jaegerSpan `json:"spans"`
	Warnings []string     `json:"warnings"`
}

type jaegerSpan struct {
	TraceID    string `json:"traceID"`
	SpanID     string `json:"spanID"`
	StartTime  *int64 `json:"startTime"`
	Duration   *int64 `json:"duration"`
	References []struct {
		Type    string `json:"refType"`
		TraceID string `json:"traceID"`
		SpanID  string `json:"spanID"`
	} `json:"references"`
	Tags []struct {
		Key   string `json:"key"`
		Type  string `json:"type"`
		Value any    `json:"value"`
	} `json:"tags"`
}

var jaegerID = regexp.MustCompile(`^[0-9a-f]{16}([0-9a-f]{16})?$`)

func validJaegerID(id string) bool {
	return jaegerID.MatchString(id) && strings.TrimLeft(id, "0") != ""
}

func validSpanID(id string) bool {
	return len(id) == 16 && validJaegerID(id)
}

// Jaeger returns entire traces, not just the spans matching the search tags.
// Never inherit scope from a process, parent, or other matching span.
func (s jaegerSpan) component(scope Scope) uuid.UUID {
	labels := make(map[string]string, 4)
	for _, tag := range s.Tags {
		switch tag.Key {
		case "team_id", "application_id", "environment_id", "rock_component_id":
			v, ok := tag.Value.(string)
			if !ok || v == "" || (tag.Type != "" && tag.Type != "string") || labels[tag.Key] != "" {
				return uuid.Nil
			}
			labels[tag.Key] = v
		}
	}
	id, err := uuid.Parse(labels["rock_component_id"])
	if err != nil || id.String() != labels["rock_component_id"] || !scope.ComponentIDs[id] || !scope.matches(labels) {
		return uuid.Nil
	}
	return id
}

// Resolve direct parent references only within this trace. A missing parent
// cannot establish a call, even when another trace reuses the span ID.
func (t jaegerTrace) calls(scope Scope, start, end time.Time) ([]Call, bool) {
	parents := make(map[string]string, len(t.Spans))
	components := make(map[string]uuid.UUID, len(t.Spans))
	for _, span := range t.Spans {
		id := span.component(scope)
		if _, duplicate := parents[span.SpanID]; duplicate || id == uuid.Nil || span.TraceID != t.TraceID || !validSpanID(span.SpanID) ||
			span.StartTime == nil || *span.StartTime < 0 || span.Duration == nil || *span.Duration < 0 {
			return nil, false
		}
		parent := ""
		for _, ref := range span.References {
			if ref.Type != "CHILD_OF" {
				continue
			}
			if parent != "" || ref.TraceID != t.TraceID || !validSpanID(ref.SpanID) {
				return nil, false
			}
			parent = ref.SpanID
		}
		parents[span.SpanID] = parent
		at := time.UnixMicro(*span.StartTime).UTC()
		if !at.Before(start) && !at.After(end) {
			components[span.SpanID] = id
		}
	}
	// Mark each parent chain by its starting span. Re-entering this chain
	// indicates a cycle; entering a previously checked chain is safe.
	visited := make(map[string]string, len(t.Spans))
	var calls []Call
	for _, span := range t.Spans {
		for id := span.SpanID; id != ""; id = parents[id] {
			if visited[id] == span.SpanID {
				return nil, false
			}
			if visited[id] != "" {
				break
			}
			visited[id] = span.SpanID
		}
		from, to := components[parents[span.SpanID]], components[span.SpanID]
		if from == uuid.Nil || to == uuid.Nil || from == to {
			continue
		}
		calls = append(calls, Call{TraceID: t.TraceID, From: from, To: to,
			At: time.UnixMicro(*span.StartTime).UTC(), DurationMS: float64(*span.Duration) / 1000})
	}
	return calls, true
}

func (c *Client) traces(ctx context.Context, scope Scope, start, end time.Time, out *Traces) {
	out.Status = StatusUnavailable
	if len(scope.ComponentIDs) == 0 {
		return
	}
	tags, _ := json.Marshal(map[string]string{
		"team_id": scope.TeamID.String(), "application_id": scope.ApplicationID.String(), "environment_id": scope.EnvironmentID.String(),
	})
	params := url.Values{
		"service": {scope.ApplicationID.String()}, "tags": {string(tags)}, "limit": {strconv.Itoa(maxTraces)},
		"start": {strconv.FormatInt(start.UnixMicro(), 10)}, "end": {strconv.FormatInt(end.UnixMicro(), 10)},
	}
	var body struct {
		Data   []jaegerTrace     `json:"data"`
		Errors []json.RawMessage `json:"errors"`
	}
	if err := c.get(ctx, c.jaeger+"/api/traces", params, &body); err != nil {
		out.Truncated = err == errTooLarge
		return
	}
	out.Truncated = len(body.Data) >= maxTraces
	if body.Data == nil || len(body.Errors) != 0 || len(body.Data) > maxTraces {
		return
	}
	calls := []Call{}
	seen := map[string]bool{}
	for _, trace := range body.Data {
		out.Truncated = out.Truncated || len(trace.Warnings) > 0
		if !validJaegerID(trace.TraceID) || seen[trace.TraceID] || len(trace.Spans) == 0 {
			return
		}
		seen[trace.TraceID] = true
		edges, ok := trace.calls(scope, start, end)
		if !ok {
			return
		}
		calls = append(calls, edges...)
	}
	sort.SliceStable(calls, func(i, j int) bool { return calls[i].At.After(calls[j].At) })
	out.Calls = calls[:min(len(calls), maxCalls)]
	out.Truncated = out.Truncated || len(calls) > maxCalls
	out.Status = dataStatus(len(out.Calls), out.Truncated)
}
