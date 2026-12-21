// Package telemetry reads bounded, tenant-scoped snapshots. Callers authorize
// the scope and log access before querying; no user-supplied selectors are used.
package telemetry

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

const (
	MaxWindow    = 24 * time.Hour
	queryTimeout = 5 * time.Second
	maxBody      = 1 << 20

	StatusOK             = "ok"
	StatusNoSamples      = "no_samples"
	StatusUnavailable    = "unavailable"
	StatusDisabled       = "disabled"
	StatusInvalidRequest = "invalid_request"
	StatusNotRequested   = "not_requested"
)

type Scope struct {
	TeamID, ApplicationID, EnvironmentID uuid.UUID
	ComponentIDs                         map[uuid.UUID]bool
}

type Result struct {
	Start       time.Time `json:"start"`
	End         time.Time `json:"end"`
	CollectedAt time.Time `json:"collected_at"`
	StepSeconds int       `json:"step_seconds"`
	Metrics     []Metric  `json:"metrics"`
	Logs        Logs      `json:"logs"`
	Alerts      Alerts    `json:"alerts"`
	Traces      Traces    `json:"traces"`
}

type Metric struct {
	Name      string   `json:"name"`
	Unit      string   `json:"unit"`
	Source    string   `json:"source"`
	Status    string   `json:"status"`
	Truncated bool     `json:"truncated"`
	Samples   []Sample `json:"samples"`
}

type Sample struct {
	At    time.Time `json:"at"`
	Value float64   `json:"value"`
}

type Logs struct {
	Source    string    `json:"source"`
	Status    string    `json:"status"`
	Truncated bool      `json:"truncated"`
	Lines     []LogLine `json:"lines"`
}

type LogLine struct {
	At   time.Time `json:"at"`
	Text string    `json:"text"`
}

type Alerts struct {
	Source    string  `json:"source"`
	Status    string  `json:"status"`
	Truncated bool    `json:"truncated"`
	Items     []Alert `json:"items"`
}

type Alert struct {
	Fingerprint string     `json:"fingerprint"`
	Name        string     `json:"name"`
	Severity    string     `json:"severity"`
	State       string     `json:"state"`
	Source      string     `json:"source"`
	StartsAt    time.Time  `json:"starts_at"`
	EndsAt      *time.Time `json:"ends_at"`
}

type Client struct {
	prometheus, loki, alertmanager, jaeger string
	http                                   *http.Client
}

// New accepts independently optional base URLs, including reverse proxy prefixes.
func New(prometheus, loki, alertmanager string, jaeger ...string) (*Client, error) {
	c := &Client{prometheus: prometheus, loki: loki, alertmanager: alertmanager}
	if len(jaeger) > 1 {
		return nil, errEndpoint
	}
	if len(jaeger) == 1 {
		c.jaeger = jaeger[0]
	}
	for _, base := range []*string{&c.prometheus, &c.loki, &c.alertmanager, &c.jaeger} {
		var err error
		*base, err = endpoint(*base)
		if err != nil {
			return nil, err
		}
	}
	c.http = &http.Client{
		Transport: &http.Transport{
			TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12},
			MaxResponseHeaderBytes: 32 << 10,
			MaxConnsPerHost:        16,
			IdleConnTimeout:        30 * time.Second,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return c, nil
}

var (
	hostLabel   = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)
	errEndpoint = errors.New("invalid telemetry endpoint")
	errRemote   = errors.New("telemetry unavailable")
	errTooLarge = errors.New("telemetry response too large")
)

func endpoint(base string) (string, error) {
	if base == "" {
		return "", nil
	}
	if len(base) > 2048 || strings.ContainsAny(base, "?#%\\") {
		return "", errEndpoint
	}
	u, err := url.Parse(base)
	if err != nil || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") || strings.HasSuffix(u.Host, ":") {
		return "", errEndpoint
	}
	host := u.Hostname()
	ip, _ := netip.ParseAddr(host)
	if ip.Is6() != strings.HasPrefix(u.Host, "[") || len(host) > 253 {
		return "", errEndpoint
	}
	if !ip.IsValid() {
		for _, part := range strings.Split(host, ".") {
			if !hostLabel.MatchString(part) {
				return "", errEndpoint
			}
		}
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return "", errEndpoint
		}
	}
	// Do not let DNS or an environment proxy route plaintext off-host.
	if u.Scheme == "http" {
		if strings.EqualFold(host, "localhost") {
			u.Host = "127.0.0.1" + strings.TrimPrefix(u.Host, host)
		} else if !ip.IsLoopback() {
			return "", errEndpoint
		}
	}
	u.Path = strings.TrimSuffix(u.Path, "/")
	if u.Path != "" && (path.Clean(u.Path) != u.Path || u.EscapedPath() != u.Path) {
		return "", errEndpoint
	}
	return u.String(), nil
}

func (c *Client) get(ctx context.Context, endpoint string, params url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"?"+params.Encode(), nil)
	if err != nil {
		return errRemote
	}
	req.Header.Set("Accept", "application/json")
	res, err := c.http.Do(req)
	if err != nil {
		return errRemote
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return errRemote
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	if len(body) > maxBody {
		return errTooLarge
	}
	if err != nil || json.Unmarshal(body, out) != nil {
		return errRemote
	}
	return nil
}

func (s Scope) filters() []string {
	return []string{
		fmt.Sprintf(`team_id="%s"`, s.TeamID),
		fmt.Sprintf(`application_id="%s"`, s.ApplicationID),
		fmt.Sprintf(`environment_id="%s"`, s.EnvironmentID),
	}
}

func (s Scope) matches(labels map[string]string) bool {
	return labels["team_id"] == s.TeamID.String() &&
		labels["application_id"] == s.ApplicationID.String() &&
		labels["environment_id"] == s.EnvironmentID.String()
}

func dataStatus(count int, truncated bool) string {
	if count > 0 {
		return StatusOK
	}
	if truncated {
		return StatusUnavailable
	}
	return StatusNoSamples
}

// Query isolates source failures and shares one deadline across all reads.
func (c *Client) Query(ctx context.Context, scope Scope, start, end time.Time, logs bool) Result {
	start, end = start.UTC(), end.UTC()
	window := end.Sub(start)
	valid := scope.TeamID != uuid.Nil && scope.ApplicationID != uuid.Nil && scope.EnvironmentID != uuid.Nil &&
		window >= time.Second && window <= MaxWindow && start.Unix() >= 0 && end.Equal(time.Unix(0, end.UnixNano()))
	status := StatusDisabled
	if !valid {
		status = StatusInvalidRequest
	}
	r := Result{Start: start, End: end,
		Logs:   Logs{Source: "loki", Status: status, Lines: []LogLine{}},
		Alerts: Alerts{Source: "alertmanager", Status: status, Items: []Alert{}},
		Traces: Traces{Status: status, Calls: []Call{}},
	}
	if !logs {
		r.Logs.Status = StatusNotRequested
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	var wg sync.WaitGroup
	if valid {
		seconds := int(window / time.Second)
		r.StepSeconds = min(seconds, max(60, (seconds+maxSamples-1)/maxSamples))
	}
	r.Metrics = make([]Metric, len(metricDefs))
	for i, def := range metricDefs {
		m := &r.Metrics[i]
		*m = Metric{Name: def.name, Unit: def.unit, Source: "prometheus", Status: status, Samples: []Sample{}}
		if valid && c != nil && c.prometheus != "" {
			wg.Go(func() { c.metric(ctx, scope, start, end, r.StepSeconds, m) })
		}
	}
	if valid && c != nil && c.loki != "" && logs {
		wg.Go(func() { c.logs(ctx, scope, start, end, &r.Logs) })
	}
	if valid && c != nil && c.alertmanager != "" {
		wg.Go(func() { c.alerts(ctx, scope, start, end, &r.Alerts) })
	}
	if valid && c != nil && c.jaeger != "" {
		wg.Go(func() { c.traces(ctx, scope, start, end, &r.Traces) })
	}
	wg.Wait()
	filterTraffic(r.Metrics)
	r.CollectedAt = time.Now().UTC()
	return r
}
