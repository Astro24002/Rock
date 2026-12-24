package resources

import (
	"encoding/json"

	"github.com/google/uuid"
)

// Decode only fields used by the resource view. In particular, annotations,
// commands, environment variables and free-form status messages stay out.
type containerSpec struct{ Name, Image string }
type podSpec struct {
	NodeName                   string
	Containers, InitContainers []containerSpec
}
type containerState struct {
	Running             *struct{}
	Waiting, Terminated *struct{ Reason string }
}
type containerStatus struct {
	Name, ImageID    string
	Ready            bool
	RestartCount     int
	State, LastState containerState
}
type template struct{ Spec podSpec }

type object struct {
	Metadata struct {
		identity
		Labels          map[string]string
		OwnerReferences []struct {
			Kind, Name string
			UID        uuid.UUID
			Controller bool
		}
	}
	Spec struct {
		podSpec
		Volumes []struct {
			PersistentVolumeClaim struct{ ClaimName string }
			ConfigMap             struct{ Name string }
			Secret                struct{ SecretName string }
		}
		Replicas, Completions *int
		Strategy              struct{ Type string }
		Template              template
		Schedule              string
		Suspend               bool
		JobTemplate           struct{ Spec struct{ Template template } }
	}
	Status struct {
		Phase, Reason, PodIP                                          string
		UpdatedReplicas, AvailableReplicas                            int
		ReadyReplicas, DesiredNumberScheduled, NumberReady, Succeeded int
		Active                                                        json.RawMessage // Job uses a count; CronJob uses a list of references.
		Conditions                                                    []struct{ Type, Status, Reason string }
		ContainerStatuses, InitContainerStatuses                      []containerStatus
	}
}

type Container struct {
	Name       string `json:"name"`
	Image      string `json:"image"`
	ImageID    string `json:"image_id,omitempty"`
	Init       bool   `json:"init"`
	Ready      bool   `json:"ready"`
	Restarts   int    `json:"restarts"`
	State      string `json:"state,omitempty"`
	LastReason string `json:"last_reason,omitempty"`
}

type Workload struct {
	UID        uuid.UUID   `json:"uid"`
	Name       string      `json:"name"`
	Created    string      `json:"created"`
	Owner      string      `json:"owner,omitempty"`
	OwnerUID   uuid.UUID   `json:"owner_uid,omitzero"`
	Node       string      `json:"node,omitempty"`
	PodIP      string      `json:"pod_ip,omitempty"`
	Strategy   string      `json:"strategy,omitempty"`
	Updated    *int        `json:"updated,omitempty"`
	Available  *int        `json:"available,omitempty"`
	Wide       []WideCell  `json:"wide,omitempty"`
	Schedule   string      `json:"schedule,omitempty"`
	Status     string      `json:"status"`
	Phase      string      `json:"phase,omitempty"` // Original Pod phase, independent of Rock readiness and deletion status.
	Reason     string      `json:"reason,omitempty"`
	Ready      int         `json:"ready"`
	Desired    int         `json:"desired"`
	Restarts   int         `json:"restarts"`
	Containers []Container `json:"containers"`
}

func (w *Workload) addContainers(specs []containerSpec, statuses []containerStatus, init bool) {
	for _, spec := range specs {
		c := Container{Name: spec.Name, Image: spec.Image, Init: init}
		for _, s := range statuses {
			if s.Name != spec.Name {
				continue
			}
			c.Ready, c.Restarts, c.ImageID = s.Ready, s.RestartCount, s.ImageID
			w.Restarts += c.Restarts
			if !init && c.Ready {
				w.Ready++
			}
			if s.LastState.Terminated != nil {
				c.LastReason = s.LastState.Terminated.Reason
			}
			switch {
			case s.State.Waiting != nil:
				c.State = s.State.Waiting.Reason
				if w.Reason == "" {
					w.Reason = c.State
				}
			case s.State.Terminated != nil:
				c.State = s.State.Terminated.Reason
			case s.State.Running != nil:
				c.State = "Running"
			}
			break
		}
		w.Containers = append(w.Containers, c)
	}
}

func (o object) workload(kind string) (identity, Workload) {
	m, s, status := o.Metadata, o.Spec, o.Status
	w := Workload{UID: m.UID, Name: m.Name, Created: m.CreationTimestamp, Status: "Unknown", Containers: []Container{}}
	for _, owner := range m.OwnerReferences {
		if owner.Controller {
			w.Owner = owner.Kind + "/" + owner.Name
			w.OwnerUID = owner.UID
			break
		}
	}
	pod := s.Template.Spec
	switch kind {
	case "pods":
		pod = s.podSpec
		w.PodIP, w.Phase = status.PodIP, status.Phase
		w.Node, w.Desired, w.Reason = pod.NodeName, len(pod.Containers), status.Reason
		if status.Phase != "" {
			w.Status = status.Phase
		}
	case "jobs":
		w.Status, w.Ready, w.Desired = "Pending", status.Succeeded, 1
		if s.Completions != nil {
			w.Desired = *s.Completions
		}
		var active int
		if json.Unmarshal(status.Active, &active) == nil && active > 0 {
			w.Status = "Running"
		}
		if s.Suspend {
			w.Status = "Suspended"
		}
		for _, condition := range status.Conditions {
			if condition.Status == "True" && (condition.Type == "Complete" || condition.Type == "Failed") {
				w.Status, w.Reason = condition.Type, condition.Reason
			}
		}
	case "cronjobs":
		pod = s.JobTemplate.Spec.Template.Spec
		w.Schedule, w.Status = s.Schedule, "Scheduled"
		if s.Suspend {
			w.Status = "Suspended"
		}
	default:
		w.Ready, w.Desired = status.ReadyReplicas, 1
		if s.Replicas != nil {
			w.Desired = *s.Replicas
		}
		if kind == "daemonsets" {
			w.Ready, w.Desired = status.NumberReady, status.DesiredNumberScheduled
		}
		if kind == "deployments" {
			w.Strategy = s.Strategy.Type
			w.Updated, w.Available = &status.UpdatedReplicas, &status.AvailableReplicas
		}
		switch {
		case w.Desired == 0:
			w.Status = "Idle"
		case w.Ready == w.Desired:
			w.Status = "Ready"
		default:
			w.Status = "NotReady"
		}
	}
	w.addContainers(pod.InitContainers, status.InitContainerStatuses, true)
	w.addContainers(pod.Containers, status.ContainerStatuses, false)
	if kind == "pods" && w.Status == "Running" && w.Ready < w.Desired {
		w.Status = "NotReady"
	}
	if m.DeletionTimestamp != nil {
		w.Status = "Terminating"
	}
	return m.identity, w
}
