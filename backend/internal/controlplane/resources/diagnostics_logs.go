package resources

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const (
	logBytes = 64 << 10
	logLines = 200
)

type LogOptions struct {
	Container   string
	since, tail int
	previous    bool
	Stream      func(*DiagnosticLog) error
}

// Never forward arbitrary client parameters to Kubernetes.
func ParseLogOptions(container, raw string) (LogOptions, error) {
	opts := LogOptions{Container: container, tail: logLines}
	query, err := url.ParseQuery(raw)
	if err != nil {
		return LogOptions{}, ErrKind
	}
	for key, values := range query {
		if len(values) != 1 {
			return LogOptions{}, ErrKind
		}
		value := values[0]
		switch key {
		case "sinceSeconds", "tailLines":
			n, err := strconv.Atoi(value)
			if err != nil || strconv.Itoa(n) != value {
				return LogOptions{}, ErrKind
			}
			if key == "sinceSeconds" && slices.Contains([]int{300, 900, 3600, 21600, 86400}, n) {
				opts.since = n
			} else if key == "tailLines" && slices.Contains([]int{200, 500, 1000, 2000, 5000}, n) {
				opts.tail = n
			} else {
				return LogOptions{}, ErrKind
			}
		case "previous":
			if value != "true" && value != "false" {
				return LogOptions{}, ErrKind
			}
			opts.previous = value == "true"
		default:
			return LogOptions{}, ErrKind
		}
	}
	return opts, nil
}

func (opts LogOptions) maxBytes() int {
	if opts.tail == 5000 {
		return 2 << 20
	}
	return min(512<<10, max(logBytes, opts.tail*320))
}

func (c *connection) openLogs(ctx context.Context, podPath string, opts LogOptions) (io.ReadCloser, error) {
	if opts.tail == 0 {
		opts.tail = logLines
	}
	q := url.Values{
		"container": {opts.Container}, "follow": {strconv.FormatBool(opts.Stream != nil)}, "timestamps": {"true"},
		"tailLines": {strconv.Itoa(opts.tail)},
	}
	client := *c.client
	if opts.Stream == nil {
		q.Set("limitBytes", strconv.Itoa(opts.maxBytes()))
	} else {
		// A lifetime byte limit would close a busy stream. Bound each batch instead.
		client.Timeout = 0
	}
	if opts.since > 0 {
		q.Set("sinceSeconds", strconv.Itoa(opts.since))
	}
	if opts.previous {
		q.Set("previous", "true")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.endpoint+podPath+"/log?"+q.Encode(), nil)
	if err != nil {
		return nil, ErrUnavailable
	}
	req.Header.Set("Authorization", "Bearer "+string(c.token))
	// The API server negotiates the Status error format before serving the plain log stream.
	req.Header.Set("Accept", "*/*")
	res, err := client.Do(req)
	if err != nil {
		return nil, ErrUnavailable
	}
	if res.StatusCode == http.StatusOK {
		return res.Body, nil
	}
	res.Body.Close()
	switch res.StatusCode {
	case 400:
		if opts.previous {
			return nil, ErrPreviousLog
		}
		return nil, ErrLogPending
	case 403:
		return nil, ErrLogRBAC
	case 401:
		return nil, ErrRBAC
	case 404, 410:
		return nil, ErrChanged
	default:
		return nil, ErrUnavailable
	}
}

func (c *connection) logs(ctx context.Context, podPath string, opts LogOptions) (*DiagnosticLog, error) {
	if opts.tail == 0 {
		opts.tail = logLines
	}
	body, err := c.openLogs(ctx, podPath, opts)
	if err != nil {
		return nil, err
	}
	defer body.Close()
	maxBytes := opts.maxBytes()
	raw, err := io.ReadAll(io.LimitReader(body, int64(maxBytes)))
	defer clear(raw)
	if err != nil {
		return nil, ErrUnavailable
	}
	// Kubelet can return HTTP 200 with an un-timestamped runtime error after
	// garbage collection. Never display that error (or its ID) as application output.
	if bytes.HasPrefix(raw, []byte("unable to retrieve container logs for ")) {
		if opts.previous {
			return nil, ErrPreviousLog
		}
		return nil, ErrLogPending
	}
	return redactLogs(raw, c.token, opts.tail, maxBytes), nil
}

var sensitiveLogLine = regexp.MustCompile(`(?i)authorization|bearer\s|basic\s+[a-z0-9+/]+=*|password|passwd|pwd\s*[:=]|api[_ -]?key|access[_ -]?key|credential|private[_ -]?key|secret|token|cookie|://[^/\s]+@|eyJ[\w-]+\.eyJ[\w-]+\.|\b(?:gh[pousr]_|github_pat_|sk-|AKIA)[a-z0-9_-]{8,}|[\x00-\x08\x0b\x0c\x0e-\x1f]`)

func redactLogs(raw, token []byte, maxLines, maxBytes int) *DiagnosticLog {
	// Kubernetes gives no continuation marker. Conservatively flag either exact limit.
	result := &DiagnosticLog{Truncated: len(raw) >= maxBytes}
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
	if len(lines) >= maxLines {
		result.Truncated = true
		lines = lines[len(lines)-maxLines:]
	}
	size := len(lines) - 1
	for i, line := range lines {
		if sensitiveLogLine.MatchString(line) || strings.Contains(line, string(token)) {
			lines[i] = "[redacted]"
		}
		size += len(lines[i])
	}
	// Short credential lines can grow during redaction.
	for size > maxBytes {
		result.Truncated = true
		size -= len(lines[0]) + 1
		lines = lines[1:]
	}
	result.Logs = strings.Join(lines, "\n")
	return result
}
