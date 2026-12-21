package telemetry

import (
	"context"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

const maxSamples = 120

var metricDefs = [...]struct{ name, unit string }{
	{"cpu", "cores"}, {"memory", "bytes"}, {"requests", "count"},
	{"success_rate", "ratio"}, {"p95", "seconds"},
}

// Both range APIs return a typed result plus optional partial-result warnings.
type rangeResponse[T any] struct {
	Status   string   `json:"status"`
	Warnings []string `json:"warnings"`
	Data     struct {
		Type   string `json:"resultType"`
		Result []T    `json:"result"`
	} `json:"data"`
}

type matrixSeries struct {
	Metric map[string]string `json:"metric"`
	Values [][]any           `json:"values"`
}

// Preserve the scope through every aggregation so it can be checked on return.
func promQL(name string, scope Scope, step int) string {
	const group = "team_id,application_id,environment_id"
	const sum = "sum by (" + group + ")"
	labels := strings.Join(scope.filters(), ",")
	switch name {
	case "cpu":
		return fmt.Sprintf(`%s(rate(container_cpu_usage_seconds_total{%s}[%ds]))`, sum, labels, step)
	case "memory":
		return fmt.Sprintf(`%s(container_memory_working_set_bytes{%s})`, sum, labels)
	case "requests":
		return fmt.Sprintf(`%s(increase(http_requests_total{%s}[%ds]))`, sum, labels, step)
	case "success_rate":
		// Absent 2xx/3xx series can mean all failures. Only use a zero
		// numerator if the denominator has status-coded traffic.
		good := fmt.Sprintf(`%s(increase(http_requests_total{%s,status=~"[23][0-9][0-9]"}[%ds]))`, sum, labels, step)
		total := fmt.Sprintf(`%s(increase(http_requests_total{%s,status=~"[1-5][0-9][0-9]"}[%ds]))`, sum, labels, step)
		return fmt.Sprintf(`(%s or (0 * %s)) / (%s > 0)`, good, total, total)
	case "p95":
		return fmt.Sprintf(`histogram_quantile(0.95,sum by (%s,le)(rate(http_request_duration_seconds_bucket{%s}[%ds])))`, group, labels, step)
	}
	panic("unknown metric")
}

func (c *Client) metric(ctx context.Context, scope Scope, start, end time.Time, step int, m *Metric) {
	m.Status = StatusUnavailable
	// Anchor the last full bucket at end. Never read a counter range before start.
	width := time.Duration(step) * time.Second
	first := end.Add(-(end.Sub(start)/width - 1) * width)
	params := url.Values{
		"query": {promQL(m.Name, scope, step)}, "step": {strconv.Itoa(step)},
		"start": {first.Format(time.RFC3339Nano)}, "end": {end.Format(time.RFC3339Nano)},
	}
	var body rangeResponse[matrixSeries]
	if err := c.get(ctx, c.prometheus+"/api/v1/query_range", params, &body); err != nil {
		m.Truncated = err == errTooLarge
		return
	}
	// Each expression reduces to at most one series. Never merge unexpected
	// series, including a valid series followed by a foreign one.
	if body.Status != "success" || body.Data.Type != "matrix" || body.Data.Result == nil || len(body.Data.Result) > 1 {
		return
	}
	m.Truncated = len(body.Warnings) > 0
	samples := make([]Sample, 0, maxSamples)
	for _, series := range body.Data.Result {
		if !scope.matches(series.Metric) || series.Values == nil {
			return
		}
		var previous time.Time
		for _, pair := range series.Values {
			if len(pair) != 2 {
				return
			}
			seconds, ok := pair[0].(float64)
			if !ok || seconds < 0 || seconds > 1e10 {
				return
			}
			at := time.UnixMilli(int64(math.Round(seconds * 1000))).UTC()
			if !at.After(previous) {
				return
			}
			previous = at
			if at.Before(start) || at.After(end) {
				continue
			}
			raw, ok := pair[1].(string)
			if !ok {
				return
			}
			if raw == "NaN" || raw == "+Inf" || raw == "-Inf" {
				continue
			}
			v, err := strconv.ParseFloat(raw, 64)
			if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || (m.Name == "success_rate" && v > 1) {
				return
			}
			if len(samples) == maxSamples {
				m.Truncated = true
				break
			}
			samples = append(samples, Sample{At: at, Value: v})
		}
	}
	m.Samples = samples
	m.Status = dataStatus(len(samples), m.Truncated)
}

// Never show latency or success at a timestamp with no evidence of requests.
func filterTraffic(metrics []Metric) {
	var requests Metric
	for _, m := range metrics {
		if m.Name == "requests" {
			requests = m
			break
		}
	}
	traffic := make(map[time.Time]bool, len(requests.Samples))
	for _, s := range requests.Samples {
		traffic[s.At] = s.Value > 0
	}
	for i := range metrics {
		m := &metrics[i]
		if (m.Name != "success_rate" && m.Name != "p95") || (m.Status != StatusOK && m.Status != StatusNoSamples) {
			continue
		}
		m.Truncated = m.Truncated || requests.Truncated
		m.Samples = slices.DeleteFunc(m.Samples, func(s Sample) bool { return !traffic[s.At] })
		if requests.Status == StatusUnavailable {
			m.Status = StatusUnavailable
		} else {
			m.Status = dataStatus(len(m.Samples), m.Truncated)
		}
	}
}
