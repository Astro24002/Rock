package workspace

import "time"

// Runtime records observations from the worker, independently of command acceptance.
type Runtime struct {
	ModelReady         bool       `json:"model_ready"`
	ModelErrorCode     string     `json:"model_error_code,omitempty"`
	Health             *Health    `json:"health,omitempty"`
	Namespace          string     `json:"namespace,omitempty"`
	SSHKeyFingerprints []string   `json:"ssh_key_fingerprints,omitempty"`
	SSHHostKey         string     `json:"ssh_host_key,omitempty"`
	SSHConfigUID       string     `json:"ssh_config_uid,omitempty"`
	Action             Action     `json:"action,omitempty"`
	AccessGeneration   string     `json:"access_generation,omitempty"`
	Phase              string     `json:"phase"`
	ErrorCode          string     `json:"error_code,omitempty"`
	Backend            string     `json:"backend,omitempty"`
	InstanceID         string     `json:"instance_id,omitempty"`
	GatewayNamespace   string     `json:"gateway_namespace,omitempty"`
	VolumeName         string     `json:"volume_name,omitempty"`
	VolumeUID          string     `json:"volume_uid,omitempty"`
	NetworkPolicyUID   string     `json:"network_policy_uid,omitempty"`
	GitPreparationUID  string     `json:"git_preparation_uid,omitempty"`
	GitSecretUID       string     `json:"git_secret_uid,omitempty"`
	RegistrySecretUID  string     `json:"registry_secret_uid,omitempty"`
	CodeReady          bool       `json:"code_ready"`
	VolumeReady        bool       `json:"volume_ready"`
	IDEReady           bool       `json:"ide_ready"`
	SSHReady           bool       `json:"ssh_ready"`
	ObservedAt         *time.Time `json:"observed_at,omitempty"`
}

const HealthFreshness = 90 * time.Second

type Health struct {
	Status    string     `json:"status"`
	ErrorCode string     `json:"error_code,omitempty"`
	CheckedAt *time.Time `json:"checked_at,omitempty"`
}

func (r Runtime) CurrentHealth(now time.Time) Health {
	if r.Health == nil || r.Health.CheckedAt == nil {
		return Health{Status: "unknown"}
	}
	value := *r.Health
	if value.CheckedAt.After(now) || !value.CheckedAt.Add(HealthFreshness).After(now) {
		value.Status = "stale"
	}
	return value
}

func (r Runtime) HealthFresh(now time.Time) bool {
	status := r.CurrentHealth(now).Status
	return status == "healthy" || status == "degraded"
}

func (r Runtime) OwnershipNamespace() string {
	if r.Namespace != "" {
		return r.Namespace
	}
	return r.GatewayNamespace
}

type Action string

const (
	ActionCreate  Action = "create"
	ActionPause   Action = "pause"
	ActionResume  Action = "resume"
	ActionRecycle Action = "recycle"
)

func (a Action) Valid() bool {
	return a == ActionCreate || a == ActionPause || a == ActionResume || a == ActionRecycle
}
func (a Action) PendingStatus() Status {
	switch a {
	case ActionPause:
		return StatusPausing
	case ActionResume:
		return StatusResuming
	case ActionRecycle:
		return StatusRecycling
	default:
		return StatusRequested
	}
}
func (a Action) RunningStatus() Status {
	if a == ActionCreate {
		return StatusProvisioning
	}
	return a.PendingStatus()
}
func (a Action) CompletedStatus() Status {
	switch a {
	case ActionPause:
		return StatusPaused
	case ActionRecycle:
		return StatusRecycled
	default:
		return StatusReady
	}
}
func (a Action) Allowed(status Status) bool {
	switch a {
	case ActionPause:
		return status == StatusReady
	case ActionResume:
		return status == StatusPaused
	case ActionRecycle:
		return status == StatusReady || status == StatusPaused || status == StatusFailed
	default:
		return false
	}
}
