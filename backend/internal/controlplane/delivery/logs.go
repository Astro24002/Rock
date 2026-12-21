package delivery

import (
	"context"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/google/uuid"
	"rock/internal/controlplane/credential"
)

var podName = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)
var sensitiveLine = regexp.MustCompile(`(?i)(authorization|bearer\s|password|passwd|api[_-]?key|credential|private key|secret|token|cookie|://[^/\s]+@)`)

func (s RuntimeState) instance(uid uuid.UUID) string {
	for _, c := range s.Components {
		for _, pod := range c.Instances {
			if pod.UID == uid && pod.Phase != "Terminating" {
				return pod.Name
			}
		}
	}
	return ""
}

// Resolve a UID on both sides of the name-based log read. Never follow a replacement Pod.
func (p Plan) Logs(ctx context.Context, cfg credential.KubeConfig, token []byte, uid uuid.UUID) (string, error) {
	state, err := p.Observe(ctx, cfg, token)
	if err != nil {
		return "", err
	}
	name := state.instance(uid)
	if uid == uuid.Nil || len(name) > 253 || !podName.MatchString(name) {
		return "", ErrConflict
	}
	client, err := cfg.Client()
	if err != nil {
		return "", err
	}
	defer client.CloseIdleConnections()
	path := "/api/v1/namespaces/" + cfg.Namespace + "/pods/" + name + "/log?container=app&tailLines=200&sinceSeconds=900&limitBytes=65536&timestamps=true"
	req, err := http.NewRequestWithContext(ctx, "GET", strings.TrimRight(cfg.Endpoint, "/")+path, nil)
	if err != nil {
		return "", credential.ErrClusterUnavailable
	}
	req.Header.Set("Authorization", "Bearer "+string(token))
	res, err := client.Do(req)
	if err != nil {
		return "", credential.ErrClusterUnavailable
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return "", credential.ErrClusterUnavailable
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, 65537))
	if err != nil || len(raw) > 65536 {
		return "", credential.ErrClusterUnavailable
	}
	defer clear(raw)
	after, err := p.Observe(ctx, cfg, token)
	if err != nil {
		return "", err
	}
	if after.instance(uid) != name {
		return "", ErrConflict
	}
	return logTail(string(raw), string(token)), nil
}

func logTail(body, token string) string {
	// A private key may occupy several lines, including a partial block at either boundary.
	if strings.Contains(strings.ToUpper(body), "PRIVATE KEY-----") {
		return "[redacted]"
	}
	lines := strings.Split(strings.TrimSuffix(body, "\n"), "\n")
	if len(lines) > 200 {
		lines = lines[len(lines)-200:]
	}
	for i, line := range lines {
		if sensitiveLine.MatchString(line) || strings.Contains(line, token) {
			lines[i] = "[redacted]"
		}
	}
	return strings.Join(lines, "\n")
}
