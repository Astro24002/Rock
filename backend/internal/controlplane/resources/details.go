package resources

import (
	"encoding/json"
	"regexp"
	"slices"
)

// Decode a single workload, never its command, env, probe payloads, annotations or messages.
type detailSource struct {
	Metadata struct {
		identity
		Generation int64
		Labels     map[string]string
	}
	Spec struct {
		detailPodSpec
		Template    struct{ Spec detailPodSpec }
		JobTemplate struct {
			Spec struct{ Template struct{ Spec detailPodSpec } }
		}
		Strategy, UpdateStrategy struct {
			Type          string
			RollingUpdate struct{ MaxSurge, MaxUnavailable json.RawMessage }
		}
		MinReadySeconds, ProgressDeadlineSeconds, RevisionHistoryLimit *int
		Parallelism, BackoffLimit                                      *int
		ConcurrencyPolicy, TimeZone                                    string
	}
	Status struct {
		HostIP, QOSClass, StartTime, CompletionTime, LastScheduleTime, LastSuccessfulTime string
		ObservedGeneration                                                                int64
		Replicas, UnavailableReplicas, Failed                                             int
		Conditions                                                                        []struct{ Type, Status, Reason, LastTransitionTime string }
		ContainerStatuses, InitContainerStatuses                                          []detailContainerStatus
	}
}

type detailPodSpec struct {
	RestartPolicy, DNSPolicy, SchedulerName string
	TerminationGracePeriodSeconds           *int
	Containers, InitContainers              []detailContainerSpec
}

type detailContainerSpec struct {
	Name, ImagePullPolicy string
	Ports                 []struct {
		ContainerPort int
		Protocol      string
	}
	Resources                                   struct{ Requests, Limits quantities }
	ReadinessProbe, LivenessProbe, StartupProbe *probeSpec
}

type quantities struct {
	CPU    string `json:"cpu,omitempty"`
	Memory string `json:"memory,omitempty"`
}

type probeSpec struct {
	HTTPGet, TCPSocket, Exec, GRPC                                       *struct{}
	InitialDelaySeconds, PeriodSeconds, TimeoutSeconds, FailureThreshold int
}

type detailContainerStatus struct {
	Name             string
	State, LastState struct {
		Running    *struct{ StartedAt string }
		Terminated *termination
	}
}

type termination struct {
	ExitCode   int    `json:"exitCode"`
	StartedAt  string `json:"startedAt,omitempty"`
	FinishedAt string `json:"finishedAt,omitempty"`
}

type WorkloadDetails struct {
	Generation         int64               `json:"generation,omitempty"`
	ObservedGeneration int64               `json:"observed_generation,omitempty"`
	Labels             map[string]string   `json:"labels,omitempty"`
	HostIP             string              `json:"host_ip,omitempty"`
	QOS                string              `json:"qos,omitempty"`
	StartTime          string              `json:"start_time,omitempty"`
	RestartPolicy      string              `json:"restart_policy,omitempty"`
	DNSPolicy          string              `json:"dns_policy,omitempty"`
	Scheduler          string              `json:"scheduler,omitempty"`
	Grace              *int                `json:"grace_seconds,omitempty"`
	Strategy           string              `json:"strategy,omitempty"`
	MaxSurge           string              `json:"max_surge,omitempty"`
	MaxUnavailable     string              `json:"max_unavailable,omitempty"`
	MinReady           *int                `json:"min_ready_seconds,omitempty"`
	Deadline           *int                `json:"deadline_seconds,omitempty"`
	History            *int                `json:"revision_history_limit,omitempty"`
	Replicas           *int                `json:"replicas,omitempty"`
	Unavailable        *int                `json:"unavailable,omitempty"`
	Parallelism        *int                `json:"parallelism,omitempty"`
	BackoffLimit       *int                `json:"backoff_limit,omitempty"`
	Failed             *int                `json:"failed,omitempty"`
	CompletionTime     string              `json:"completion_time,omitempty"`
	ConcurrencyPolicy  string              `json:"concurrency_policy,omitempty"`
	TimeZone           string              `json:"time_zone,omitempty"`
	LastSchedule       string              `json:"last_schedule,omitempty"`
	LastSuccess        string              `json:"last_success,omitempty"`
	Conditions         []workloadCondition `json:"conditions,omitempty"`
	Containers         []containerDetails  `json:"containers,omitempty"`
}

type workloadCondition struct {
	Type    string `json:"type"`
	Status  string `json:"status"`
	Reason  string `json:"reason,omitempty"`
	Changed string `json:"changed,omitempty"`
}

type containerDetails struct {
	Name       string          `json:"name"`
	PullPolicy string          `json:"pull_policy,omitempty"`
	Ports      []containerPort `json:"ports,omitempty"`
	Requests   quantities      `json:"requests,omitzero"`
	Limits     quantities      `json:"limits,omitzero"`
	Probes     []probe         `json:"probes,omitempty"`
	Started    string          `json:"started,omitempty"`
	Terminated *termination    `json:"terminated,omitempty"`
	Previous   *termination    `json:"previous,omitempty"`
}

type containerPort struct {
	Port     int    `json:"port"`
	Protocol string `json:"protocol"`
}

type probe struct {
	Kind     string `json:"kind"`
	Method   string `json:"method"`
	Delay    int    `json:"delay"`
	Period   int    `json:"period"`
	Timeout  int    `json:"timeout"`
	Failures int    `json:"failures"`
}

func (c *containerDetails) addProbe(kind string, p *probeSpec) {
	if p == nil {
		return
	}
	var method string
	switch {
	case p.HTTPGet != nil:
		method = "HTTP"
	case p.TCPSocket != nil:
		method = "TCP"
	case p.GRPC != nil:
		method = "gRPC"
	case p.Exec != nil:
		method = "Exec"
	default:
		return
	}
	c.Probes = append(c.Probes, probe{kind, method, p.InitialDelaySeconds, p.PeriodSeconds, p.TimeoutSeconds, p.FailureThreshold})
}

var rolloutValue = regexp.MustCompile(`^[0-9]+%?$`)

func rolloutLimit(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		s = string(raw)
	}
	if rolloutValue.MatchString(s) {
		return s
	}
	return ""
}

func (o *detailSource) details(kind string) *WorkloadDetails {
	s, status := &o.Spec, &o.Status
	d := &WorkloadDetails{Generation: o.Metadata.Generation, ObservedGeneration: status.ObservedGeneration, Labels: map[string]string{}, StartTime: status.StartTime}
	for _, key := range []string{"app", "component", "tier", "app.kubernetes.io/name", "app.kubernetes.io/instance", "app.kubernetes.io/version", "app.kubernetes.io/component", "app.kubernetes.io/managed-by", "app.kubernetes.io/part-of", "pod-template-hash"} {
		if value := o.Metadata.Labels[key]; value != "" {
			d.Labels[key] = value
		}
	}
	pod := &s.Template.Spec
	switch kind {
	case "pods":
		pod = &s.detailPodSpec
		d.HostIP, d.QOS = status.HostIP, status.QOSClass
	case "cronjobs":
		pod = &s.JobTemplate.Spec.Template.Spec
		d.ConcurrencyPolicy, d.TimeZone, d.LastSchedule, d.LastSuccess = s.ConcurrencyPolicy, s.TimeZone, status.LastScheduleTime, status.LastSuccessfulTime
	case "jobs":
		d.Parallelism, d.BackoffLimit, d.Failed, d.CompletionTime = s.Parallelism, s.BackoffLimit, &status.Failed, status.CompletionTime
	default:
		strategy := s.UpdateStrategy
		if kind == "deployments" {
			strategy = s.Strategy
			d.Replicas, d.Unavailable, d.Deadline = &status.Replicas, &status.UnavailableReplicas, s.ProgressDeadlineSeconds
		}
		d.Strategy, d.MinReady, d.History = strategy.Type, s.MinReadySeconds, s.RevisionHistoryLimit
		d.MaxSurge, d.MaxUnavailable = rolloutLimit(strategy.RollingUpdate.MaxSurge), rolloutLimit(strategy.RollingUpdate.MaxUnavailable)
	}
	d.RestartPolicy, d.DNSPolicy, d.Scheduler, d.Grace = pod.RestartPolicy, pod.DNSPolicy, pod.SchedulerName, pod.TerminationGracePeriodSeconds
	for _, condition := range status.Conditions {
		switch condition.Type {
		case "Ready", "ContainersReady", "Initialized", "PodScheduled", "PodReadyToStartContainers", "DisruptionTarget", "Available", "Progressing", "ReplicaFailure", "Complete", "Failed", "Suspended", "FailureTarget", "SuccessCriteriaMet":
		default:
			continue
		}
		if !slices.Contains([]string{"True", "False", "Unknown"}, condition.Status) {
			continue
		}
		reason := condition.Reason
		switch reason {
		case "Unschedulable", "ContainersNotReady", "ContainersNotInitialized", "PodCompleted", "PodFailed", "MinimumReplicasAvailable", "MinimumReplicasUnavailable", "NewReplicaSetAvailable", "NewReplicaSetCreated", "ReplicaSetUpdated", "ProgressDeadlineExceeded", "FailedCreate", "FailedDelete", "BackoffLimitExceeded", "DeadlineExceeded", "Completed":
		default:
			reason = ""
		}
		d.Conditions = append(d.Conditions, workloadCondition{condition.Type, condition.Status, reason, condition.LastTransitionTime})
	}
	states := map[string]detailContainerStatus{}
	for _, state := range slices.Concat(status.ContainerStatuses, status.InitContainerStatuses) {
		states[state.Name] = state
	}
	for _, spec := range slices.Concat(pod.Containers, pod.InitContainers) {
		state := states[spec.Name]
		c := containerDetails{Name: spec.Name, PullPolicy: spec.ImagePullPolicy, Requests: spec.Resources.Requests, Limits: spec.Resources.Limits, Terminated: state.State.Terminated, Previous: state.LastState.Terminated}
		if state.State.Running != nil {
			c.Started = state.State.Running.StartedAt
		}
		for _, p := range spec.Ports {
			c.Ports = append(c.Ports, containerPort{p.ContainerPort, p.Protocol})
		}
		c.addProbe("startup", spec.StartupProbe)
		c.addProbe("readiness", spec.ReadinessProbe)
		c.addProbe("liveness", spec.LivenessProbe)
		d.Containers = append(d.Containers, c)
	}
	return d
}
