package telemetry

import (
	"context"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxLines    = 200
	maxLogBytes = 64 << 10
)

var sensitive = regexp.MustCompile(`(?i)authorization|bearer\s|basic\s+[a-z0-9+/]+=*|password|passwd|pwd\s*[:=]|api[_ -]?key|credential|private[_ -]?key|secret|token|cookie|://[^/\s]+@|eyJ[\w-]+\.eyJ[\w-]+\.|\b(?:gh[pousr]_|github_pat_|sk-|AKIA)[a-z0-9_-]{8,}`)

type stream struct {
	Labels map[string]string `json:"stream"`
	Values [][]any           `json:"values"`
}

func (c *Client) logs(ctx context.Context, scope Scope, start, end time.Time, out *Logs) {
	out.Status = StatusUnavailable
	params := url.Values{
		"query": {"{" + strings.Join(scope.filters(), ",") + "}"},
		"start": {strconv.FormatInt(start.UnixNano(), 10)}, "end": {strconv.FormatInt(end.UnixNano(), 10)},
		"direction": {"backward"}, "limit": {strconv.Itoa(maxLines + 1)},
	}
	var body rangeResponse[stream]
	if err := c.get(ctx, c.loki+"/loki/api/v1/query_range", params, &body); err != nil {
		out.Truncated = err == errTooLarge
		return
	}
	if body.Status != "success" || body.Data.Type != "streams" || body.Data.Result == nil {
		return
	}
	lines := make([]LogLine, 0, maxLines+1)
	for _, s := range body.Data.Result {
		if !scope.matches(s.Labels) || s.Values == nil {
			return
		}
		// A private key can span entries and either boundary of the window.
		first := len(lines)
		privateKey := false
		for _, entry := range s.Values {
			// Loki may append structured metadata; never forward it.
			if len(entry) != 2 && len(entry) != 3 {
				return
			}
			raw, ok := entry[0].(string)
			if !ok {
				return
			}
			ns, err := strconv.ParseInt(raw, 10, 64)
			text, ok := entry[1].(string)
			if err != nil || !ok {
				return
			}
			privateKey = privateKey || strings.Contains(strings.ToUpper(text), "PRIVATE KEY-----")
			at := time.Unix(0, ns).UTC()
			if at.Before(start) || at.After(end) {
				continue
			}
			if sensitive.MatchString(text) {
				text = "[redacted]"
			}
			lines = append(lines, LogLine{At: at, Text: text})
		}
		if privateKey {
			for i := first; i < len(lines); i++ {
				lines[i].Text = "[redacted]"
			}
		}
	}
	sort.SliceStable(lines, func(i, j int) bool { return lines[i].At.After(lines[j].At) })
	out.Truncated = len(body.Warnings) > 0 || len(lines) > maxLines
	remaining := maxLogBytes
	for _, line := range lines[:min(len(lines), maxLines)] {
		if len(line.Text) > remaining {
			out.Truncated = true
			for remaining > 0 && !utf8.RuneStart(line.Text[remaining]) {
				remaining--
			}
			if remaining == 0 {
				break
			}
			line.Text = line.Text[:remaining]
		}
		out.Lines = append(out.Lines, line)
		remaining -= len(line.Text)
	}
	out.Status = dataStatus(len(out.Lines), out.Truncated)
}
