package resources

import (
	"context"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
)

type Diagnostic struct {
	Events    []DiagnosticEvent  `json:"events,omitzero"`
	Metrics   []DiagnosticMetric `json:"metrics,omitempty"`
	SampledAt string             `json:"sampled_at,omitempty"`
	*DiagnosticLog
}

type DiagnosticEvent struct {
	Type   string `json:"type"`
	Reason string `json:"reason"`
	Count  int    `json:"count"`
	At     string `json:"at"`
}

type DiagnosticMetric struct {
	Container string `json:"container"`
	CPU       string `json:"cpu"`
	Memory    string `json:"memory"`
}

type DiagnosticLog struct {
	Logs      string `json:"logs"`
	Truncated bool   `json:"truncated"`
}

func (r *Reader) diagnosticGrant(team uuid.UUID, ns string, logs bool, expected uuid.UUID) (uuid.UUID, error) {
	grants, err := r.grants(team)
	if err != nil {
		return uuid.Nil, err
	}
	g, ok := grants[ns]
	if !ok || (expected != uuid.Nil && g.UID != expected) {
		return uuid.Nil, ErrDenied
	}
	if logs && !g.Logs {
		return uuid.Nil, ErrLogsDisabled
	}
	return g.UID, nil
}

func (r *Reader) Diagnose(ctx context.Context, team uuid.UUID, ns, kind, name string, uid uuid.UUID, action, container string) (Diagnostic, error) {
	group := workloadGroups[kind]
	logs := action == "logs"
	if group == "" || uid == uuid.Nil || len(name) > 253 {
		return Diagnostic{}, ErrKind
	}
	switch action {
	case "events":
	case "metrics", "logs":
		if kind != "pods" {
			return Diagnostic{}, ErrKind
		}
	default:
		return Diagnostic{}, ErrKind
	}
	if (logs && (len(container) > 63 || !namespaceName.MatchString(container))) || (!logs && container != "") {
		return Diagnostic{}, ErrKind
	}
	for label := range strings.SplitSeq(name, ".") {
		if !namespaceName.MatchString(label) {
			return Diagnostic{}, ErrKind
		}
	}
	nsID, err := r.diagnosticGrant(team, ns, logs, uuid.Nil)
	if err != nil {
		return Diagnostic{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	c, err := r.connect(ns)
	if err != nil {
		return Diagnostic{}, err
	}
	defer c.client.CloseIdleConnections()
	defer clear(c.token)
	if err := c.verify(ctx, ns, nsID); err != nil {
		return Diagnostic{}, err
	}
	path := group + "/namespaces/" + ns + "/" + kind + "/" + name
	// Kubernetes log and metrics URLs identify a Pod by name only.
	readTarget := func() (object, error) {
		var o object
		if err := c.get(ctx, path, "application/json", &o); err != nil {
			return object{}, err
		}
		m := o.Metadata
		if m.Namespace != ns || m.Name != name || m.UID != uid || m.DeletionTimestamp != nil || (logs && !o.containerNames()[container]) {
			return object{}, ErrChanged
		}
		return o, nil
	}
	target, err := readTarget()
	if err != nil {
		return Diagnostic{}, err
	}
	var result Diagnostic
	switch action {
	case "events":
		result.Events, err = c.events(ctx, target.Metadata.identity)
	case "metrics":
		result, err = c.metrics(ctx, target)
	case "logs":
		if _, err := r.diagnosticGrant(team, ns, true, nsID); err != nil {
			return Diagnostic{}, err
		}
		result.DiagnosticLog, err = c.logs(ctx, path, container)
	}
	if err != nil {
		return Diagnostic{}, err
	}
	if _, err := readTarget(); err != nil {
		return Diagnostic{}, err
	}
	if err := c.verify(ctx, ns, nsID); err != nil {
		return Diagnostic{}, err
	}
	if _, err := r.diagnosticGrant(team, ns, logs, nsID); err != nil {
		return Diagnostic{}, err
	}
	return result, nil
}

func (o *object) containerNames() map[string]bool {
	names := map[string]bool{}
	for _, specs := range [][]containerSpec{o.Spec.Containers, o.Spec.InitContainers} {
		for _, spec := range specs {
			names[spec.Name] = true
		}
	}
	return names
}

// Even reason is supplied by the event producer, not a Kubernetes enum.
func eventReason(reason string) string {
	switch reason {
	case "Scheduled", "FailedScheduling", "Preempted", "NotTriggerScaleUp", "TriggeredScaleUp",
		"Pulling", "Pulled", "Created", "Started", "Killing", "Failed", "BackOff", "Unhealthy",
		"FailedMount", "FailedAttachVolume", "SuccessfulAttachVolume", "FailedCreatePodSandBox",
		"FailedToRetrieveImagePullSecret", "SandboxChanged", "Evicted", "NodeNotReady", "OOMKilling",
		"ScalingReplicaSet", "SuccessfulCreate", "SuccessfulDelete", "FailedCreate", "FailedDelete",
		"Completed", "SawCompletedJob", "MissSchedule", "BackoffLimitExceeded", "DeadlineExceeded":
		return reason
	}
	return "Other"
}

func (c *connection) events(ctx context.Context, target identity) ([]DiagnosticEvent, error) {
	path := "/api/v1/namespaces/" + target.Namespace + "/events?"
	q := url.Values{"limit": {"100"}, "fieldSelector": {"involvedObject.uid=" + target.UID.String()}}
	out := []DiagnosticEvent{}
	for page := 0; page < 25; page++ {
		var list struct {
			Metadata struct{ Continue string }
			Items    []struct {
				Metadata struct {
					Namespace         string
					CreationTimestamp time.Time
				}
				InvolvedObject                           identity
				Type, Reason                             string
				Count                                    int
				LastTimestamp, EventTime, FirstTimestamp time.Time
				Series                                   struct {
					Count            int
					LastObservedTime time.Time
				}
			}
		}
		if err := c.get(ctx, path+q.Encode(), "application/json", &list); err != nil {
			return nil, err
		}
		if list.Items == nil {
			return nil, ErrUnavailable
		}
		if len(list.Items) > 100 || len(list.Metadata.Continue) > 4096 {
			return nil, ErrLimit
		}
		for _, e := range list.Items {
			ref := e.InvolvedObject
			if e.Metadata.Namespace != target.Namespace || ref.UID != target.UID || ref.Namespace != target.Namespace || ref.Name != target.Name {
				continue
			}
			if e.Type != "Normal" && e.Type != "Warning" {
				e.Type = "Other"
			}
			item := DiagnosticEvent{Type: e.Type, Reason: eventReason(e.Reason), Count: max(1, e.Count, e.Series.Count)}
			for _, at := range []time.Time{e.Series.LastObservedTime, e.LastTimestamp, e.EventTime, e.FirstTimestamp, e.Metadata.CreationTimestamp} {
				if !at.IsZero() {
					item.At = at.UTC().Format(time.RFC3339Nano)
					break
				}
			}
			out = append(out, item)
		}
		if list.Metadata.Continue == "" {
			return out, nil
		}
		q.Set("continue", list.Metadata.Continue)
	}
	return nil, ErrLimit
}

// Preserve nonnegative Kubernetes quantities verbatim, including nano-CPU and binary memory.
var usageQuantity = regexp.MustCompile(`^\+?([0-9]+(\.[0-9]*)?|\.[0-9]+)([numkMGTPE]|[KMGTPE]i|[eE][+-]?[0-9]+)?$`)

func (c *connection) metrics(ctx context.Context, pod object) (Diagnostic, error) {
	var sample struct {
		Metadata   struct{ Name, Namespace, UID string }
		Timestamp  time.Time
		Window     string
		Containers []struct {
			Name  string
			Usage struct{ CPU, Memory string }
		}
	}
	m := pod.Metadata
	path := "/apis/metrics.k8s.io/v1beta1/namespaces/" + m.Namespace + "/pods/" + m.Name
	if err := c.get(ctx, path, "application/json", &sample); err != nil {
		if err == ErrRBAC || err == ErrLimit {
			return Diagnostic{}, err
		}
		return Diagnostic{}, ErrMetricsUnavailable
	}
	id, at := sample.Metadata, sample.Timestamp
	if id.Namespace != m.Namespace || id.Name != m.Name || (id.UID != "" && id.UID != m.UID.String()) {
		return Diagnostic{}, ErrMetricsUnavailable
	}
	if at.IsZero() || at.After(time.Now().Add(time.Minute)) || len(sample.Containers) == 0 {
		return Diagnostic{}, ErrMetricsUnavailable
	}
	// Without a UID even the start of the reported window must belong to this Pod.
	created, err := time.Parse(time.RFC3339Nano, m.CreationTimestamp)
	if at.Before(created) || (id.UID == "" && (err != nil || created.IsZero() || !at.After(created))) {
		return Diagnostic{}, ErrMetricsUnavailable
	}
	if id.UID == "" && sample.Window != "" {
		window, err := time.ParseDuration(sample.Window)
		if err != nil || window <= 0 || at.Add(-window).Before(created) {
			return Diagnostic{}, ErrMetricsUnavailable
		}
	}
	result := Diagnostic{SampledAt: at.UTC().Format(time.RFC3339Nano)}
	remaining := pod.containerNames()
	for _, item := range sample.Containers {
		cpu, mem := item.Usage.CPU, item.Usage.Memory
		if len(item.Name) > 63 || !namespaceName.MatchString(item.Name) || !remaining[item.Name] ||
			len(cpu) > 64 || len(mem) > 64 || !usageQuantity.MatchString(cpu) || !usageQuantity.MatchString(mem) {
			return Diagnostic{}, ErrMetricsUnavailable
		}
		delete(remaining, item.Name)
		result.Metrics = append(result.Metrics, DiagnosticMetric{Container: item.Name, CPU: cpu, Memory: mem})
	}
	return result, nil
}
