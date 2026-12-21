package telemetry

import (
	"context"
	"net/url"
	"regexp"
	"sort"
	"time"
)

const maxAlerts = 100

type remoteAlert struct {
	Labels      map[string]string `json:"labels"`
	Fingerprint string            `json:"fingerprint"`
	StartsAt    time.Time         `json:"startsAt"`
	EndsAt      time.Time         `json:"endsAt"`
	UpdatedAt   time.Time         `json:"updatedAt"`
	Status      struct {
		State string `json:"state"`
	} `json:"status"`
}

var fingerprint = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,128}$`)

func alertLabel(value string) string {
	if len(value) > 256 || sensitive.MatchString(value) {
		return "[redacted]"
	}
	return value
}

// The v2 endpoint is a snapshot, not an archive. EndsAt can be a future
// expiry for a firing alert, so do not synthesize a recovery event from it.
func (c *Client) alerts(ctx context.Context, scope Scope, start, end time.Time, out *Alerts) {
	out.Status = StatusUnavailable
	var body []remoteAlert
	if err := c.get(ctx, c.alertmanager+"/api/v2/alerts", url.Values{"filter": scope.filters()}, &body); err != nil {
		out.Truncated = err == errTooLarge
		return
	}
	if body == nil {
		return
	}
	latest := make(map[string]remoteAlert)
	for _, a := range body {
		if !scope.matches(a.Labels) || !fingerprint.MatchString(a.Fingerprint) || a.Labels["alertname"] == "" ||
			a.StartsAt.IsZero() || (!a.EndsAt.IsZero() && a.EndsAt.Before(a.StartsAt)) {
			return
		}
		switch a.Status.State {
		case "active", "suppressed", "unprocessed", "resolved":
		default:
			return
		}
		if a.StartsAt.After(end) || (!a.EndsAt.IsZero() && a.EndsAt.Before(start)) {
			continue
		}
		old, exists := latest[a.Fingerprint]
		if !exists || a.UpdatedAt.After(old.UpdatedAt) || (a.UpdatedAt.Equal(old.UpdatedAt) && a.StartsAt.After(old.StartsAt)) {
			latest[a.Fingerprint] = a
		}
	}
	for _, a := range latest {
		item := Alert{Fingerprint: a.Fingerprint, Name: alertLabel(a.Labels["alertname"]), Severity: alertLabel(a.Labels["severity"]),
			State: a.Status.State, Source: out.Source, StartsAt: a.StartsAt.UTC()}
		if !a.EndsAt.IsZero() {
			until := a.EndsAt.UTC()
			item.EndsAt = &until
		}
		out.Items = append(out.Items, item)
	}
	sort.Slice(out.Items, func(i, j int) bool {
		a, b := out.Items[i], out.Items[j]
		if a.StartsAt.Equal(b.StartsAt) {
			return a.Fingerprint < b.Fingerprint
		}
		return a.StartsAt.After(b.StartsAt)
	})
	if len(out.Items) > maxAlerts {
		out.Truncated = true
		out.Items = out.Items[:maxAlerts]
	}
	out.Status = dataStatus(len(out.Items), out.Truncated)
}
