package httpapi

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"rock/internal/controlplane/account"
	"rock/internal/controlplane/resources"
)

type statusContainer struct{ Name string }

func (k *statusCluster) podPath() string {
	return "/api/v1/namespaces/" + k.namespace + "/pods/" + k.pod
}

func (k *statusCluster) verifyContainer(ctx context.Context, container string) int {
	if k == nil || k.pod == "" || k.uid == "" {
		return 503
	}
	var pod struct {
		Kind     string
		Metadata struct {
			Name, Namespace, UID string
			Labels               map[string]string
			OwnerReferences      []struct {
				Kind, Name string
				Controller bool
			}
			DeletionTimestamp *string
		}
		Spec struct{ Containers, InitContainers []statusContainer }
	}
	if code := k.read(ctx, k.podPath(), nil, &pod); code != 200 {
		// Reserve 401/403 for the browser session and the user's platform role.
		return 503
	}
	m := pod.Metadata
	const label = "app.kubernetes.io/"
	release := m.Labels[label+"instance"]
	if pod.Kind != "Pod" || m.Name != k.pod || m.Namespace != k.namespace || m.UID != k.uid || m.DeletionTimestamp != nil ||
		m.Labels[label+"name"] != "rock" || m.Labels[label+"component"] != "server" || !resourceLabel.MatchString(release) {
		return 409
	}
	if release[0] >= '0' && release[0] <= '9' {
		release = "rock-" + release
	}
	owned := false
	for _, o := range m.OwnerReferences {
		hash, server := strings.CutPrefix(o.Name, release+"-server-")
		suffix, replica := strings.CutPrefix(k.pod, o.Name+"-")
		if o.Controller && o.Kind == "ReplicaSet" && server && replica && replicaPart.MatchString(hash) && replicaPart.MatchString(suffix) {
			owned = true
		}
	}
	if !owned || !slices.Contains(pod.Spec.Containers, statusContainer{"server"}) {
		return 409
	}
	if container != "server" && !slices.Contains(pod.Spec.InitContainers, statusContainer{container}) {
		return 404
	}
	return 200
}

var replicaPart = regexp.MustCompile(`^[a-z0-9]+$`)

func (h handlers) platformLogs(c *gin.Context) {
	container := c.Param("container")
	query := c.Request.URL.Query()
	_, err := resources.ParseLogOptions(container, c.Request.URL.RawQuery)
	if !slices.Contains([]string{"server", "migrate", "wait-database"}, container) || err != nil || query.Has("previous") || query.Has("sinceSeconds") {
		writeError(c, 422, "INVALID_LOG_TARGET", "无效的容器或日志窗口")
		return
	}
	tail, _ := strconv.Atoi(query.Get("tailLines"))
	if tail == 0 {
		tail = 200
	}
	user := sessionFrom(c).User.ID
	raw, _ := c.Cookie(browserCookie)
	access := func(ctx context.Context) int {
		if h.accounts == nil {
			return 401
		}
		principal, err := h.accounts.Authenticate(ctx, raw)
		if err != nil && !errors.Is(err, account.ErrInvalidSession) {
			return 503
		}
		if err != nil || principal.Subject != user {
			return 401
		}
		ok, err := hasActivePlatformAdmin(ctx, user, h.platformRoles, h.clock)
		if err != nil {
			return 503
		}
		if !ok {
			return 403
		}
		return 200
	}
	k := openStatusCluster()
	defer k.close()
	code := k.stream(c, container, tail, access)
	if code == 200 || c.Request.Context().Err() != nil {
		return
	}
	if c.Writer.Written() {
		_ = writeLogFrame(c, gin.H{"error": code})
		return
	}
	writeError(c, code, "SERVICE_LOG_UNAVAILABLE", "无法读取本实例日志")
}

func (k *statusCluster) stream(c *gin.Context, container string, tail int, access func(context.Context) int) int {
	follow := c.GetHeader("Accept") == "text/event-stream"
	ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Minute)
	defer cancel()
	if code := k.verifyContainer(ctx, container); code != 200 {
		return code
	}
	q := url.Values{"container": {container}, "tailLines": {strconv.Itoa(tail)}, "timestamps": {"true"}, "follow": {strconv.FormatBool(follow)}}
	client := *k.client
	if follow {
		client.Timeout = 0
	} else {
		q.Set("limitBytes", strconv.Itoa(2<<20))
	}
	// The normal client timeout would also terminate a healthy follow response.
	reader := *k
	reader.client = &client
	res, err := reader.request(ctx, k.podPath()+"/log?"+q.Encode(), nil)
	if err != nil {
		return 503
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return 503
	}
	flush := func(batch *resources.DiagnosticLog) int {
		// The log subresource addresses a Pod by name, not UID. Verify again
		// after opening, before any data (including the first batch) escapes.
		check, done := context.WithTimeout(ctx, 3*time.Second)
		defer done()
		if code := k.verifyContainer(check, container); code != 200 {
			return code
		}
		if code := access(check); code != 200 {
			return code
		}
		if !follow {
			writeSuccess(c, 200, batch)
		} else if writeLogFrame(c, batch) != nil {
			return 503
		}
		return 200
	}
	code := readServiceLogs(ctx, res.Body, container, tail, follow, flush)
	// A clean end lets the browser renew its bounded follow request.
	if follow && c.Writer.Written() && ctx.Err() == context.DeadlineExceeded && code == 503 {
		return 200
	}
	return code
}

func readServiceLogs(ctx context.Context, body io.Reader, container string, tail int, follow bool, flush func(*resources.DiagnosticLog) int) int {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	lines := make(chan string, 32)
	scanner := bufio.NewScanner(body)
	go func() {
		defer close(lines)
		for scanner.Scan() {
			select {
			case lines <- scanner.Text():
			case <-ctx.Done():
				return
			}
		}
	}()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	var batch []string
	size, dropped := 0, false
	last := time.Now()
	for {
		select {
		case <-ctx.Done():
			return 503
		case line, ok := <-lines:
			if !ok {
				if scanner.Err() != nil {
					return 503
				}
				return flush(&resources.DiagnosticLog{Logs: strings.Join(batch, "\n"), Truncated: dropped || len(batch) == tail})
			}
			line = safeServiceLine(container, line)
			batch = append(batch, line)
			size += len(line) + 1
			for len(batch) > tail || size > 2<<20 {
				size -= len(batch[0]) + 1
				batch[0] = ""
				batch = batch[1:]
				dropped = true
			}
		case <-tick.C:
			if !follow || len(batch) == 0 && time.Since(last) < 5*time.Second {
				continue
			}
			if code := flush(&resources.DiagnosticLog{Logs: strings.Join(batch, "\n"), Truncated: dropped || len(batch) == tail}); code != 200 {
				return code
			}
			batch, size, dropped, last = nil, 0, false, time.Now()
		}
	}
}

var migrationLine = regexp.MustCompile(`^([0-9]{1,8})/(u|d) [a-z0-9_]+ \(([0-9.]+[a-zµ]+)\)$`)
var serviceRoute = regexp.MustCompile(`^/(?:[a-zA-Z0-9:_./*-]{0,180})$`)

// Project the known Rock log formats. Never relay raw lines: request IDs,
// error strings, bootstrap failures and SQL can contain arbitrary user input.
func safeServiceLine(container, line string) string {
	stamp, text, ok := strings.Cut(line, " ")
	at, err := time.Parse(time.RFC3339Nano, stamp)
	if !ok || err != nil {
		return "[redacted]"
	}
	prefix := at.UTC().Format(time.RFC3339Nano) + " "
	if container == "migrate" {
		if text == "no change" {
			return prefix + "INFO no change"
		}
		if parts := migrationLine.FindStringSubmatch(text); parts != nil {
			return prefix + "INFO migration " + parts[1] + "/" + parts[2] + " " + parts[3]
		}
		if strings.HasPrefix(text, "error:") {
			return prefix + "ERROR migration failed [redacted]"
		}
	}
	if container == "wait-database" && strings.HasPrefix(text, "control-plane bootstrap failed:") {
		return prefix + "ERROR control-plane bootstrap failed [redacted]"
	}
	var entry struct {
		Level, Msg, Method, Route string
		Status                    int
		Duration                  *float64 `json:"duration_ms"`
	}
	if container != "server" || json.Unmarshal([]byte(text), &entry) != nil || !slices.Contains([]string{"INFO", "WARN", "ERROR", "DEBUG"}, entry.Level) {
		return prefix + "[redacted]"
	}
	prefix += entry.Level + " "
	switch entry.Msg {
	case "HTTP request":
		if slices.Contains([]string{"GET", "HEAD", "POST", "PUT", "DELETE", "PATCH", "OPTIONS"}, entry.Method) && serviceRoute.MatchString(entry.Route) {
			entry.Msg += " " + entry.Method + " " + entry.Route
		}
		entry.Msg += fmt.Sprintf(" %d", entry.Status)
	case "server starting", "server stopping", "server stopped", "server failed", "HTTP server listening", "database connected", "database pool configured", "database query failed", "slow database query",
		"resource history cleanup failed", "resource history cleanup completed", "resource history grants unavailable", "resource history stream interrupted", "platform audit write failed", "platform audit retention failed",
		"runtime observation could not be saved", "runtime observation queue unavailable":
	default:
		return prefix + "[redacted]"
	}
	if entry.Duration != nil {
		entry.Msg += fmt.Sprintf(" %.2fms", *entry.Duration)
	}
	return prefix + entry.Msg
}
