package resources

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

const (
	logBytes = 64 << 10
	logLines = 200
)

func (c *connection) logs(ctx context.Context, podPath, container string) (*DiagnosticLog, error) {
	// Read the current container even when it has already exited. No follow or streaming proxy.
	q := url.Values{
		"container": {container}, "follow": {"false"}, "timestamps": {"true"},
		"sinceSeconds": {"900"}, "tailLines": {strconv.Itoa(logLines)}, "limitBytes": {strconv.Itoa(logBytes)},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.endpoint+podPath+"/log?"+q.Encode(), nil)
	if err != nil {
		return nil, ErrUnavailable
	}
	req.Header.Set("Authorization", "Bearer "+string(c.token))
	// The API server negotiates the Status error format before serving the plain log stream.
	req.Header.Set("Accept", "*/*")
	res, err := c.client.Do(req)
	if err != nil {
		return nil, ErrUnavailable
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case 403:
		return nil, ErrLogRBAC
	case 401:
		return nil, ErrRBAC
	case 404, 410:
		return nil, ErrChanged
	case 200:
	default:
		return nil, ErrUnavailable
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, logBytes))
	defer clear(raw)
	if err != nil {
		return nil, ErrUnavailable
	}
	return redactLogs(raw, c.token), nil
}

var sensitiveLogLine = regexp.MustCompile(`(?i)authorization|bearer\s|basic\s+[a-z0-9+/]+=*|password|passwd|pwd\s*[:=]|api[_ -]?key|access[_ -]?key|credential|private[_ -]?key|secret|token|cookie|://[^/\s]+@|eyJ[\w-]+\.eyJ[\w-]+\.|\b(?:gh[pousr]_|github_pat_|sk-|AKIA)[a-z0-9_-]{8,}|[\x00-\x08\x0b\x0c\x0e-\x1f]`)

func redactLogs(raw, token []byte) *DiagnosticLog {
	// Kubernetes gives no continuation marker. Conservatively flag either exact limit.
	result := &DiagnosticLog{Truncated: len(raw) >= logBytes}
	body := strings.ToValidUTF8(string(raw), "?")
	if strings.Contains(strings.ToUpper(body), "PRIVATE KEY-----") {
		result.Logs = "[redacted]"
		return result
	}
	if result.Truncated && !strings.HasSuffix(body, "\n") {
		// Never expose the fragment of a credential cut off by limitBytes.
		body = body[:strings.LastIndexByte(body, '\n')+1]
	}
	lines := strings.Split(strings.TrimSuffix(body, "\n"), "\n")
	if len(lines) >= logLines {
		result.Truncated = true
		lines = lines[len(lines)-logLines:]
	}
	size := len(lines) - 1
	for i, line := range lines {
		if sensitiveLogLine.MatchString(line) || strings.Contains(line, string(token)) {
			lines[i] = "[redacted]"
		}
		size += len(lines[i])
	}
	// Short credential lines can grow during redaction.
	for size > logBytes {
		result.Truncated = true
		size -= len(lines[0]) + 1
		lines = lines[1:]
	}
	result.Logs = strings.Join(lines, "\n")
	return result
}
