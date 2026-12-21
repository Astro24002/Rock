package delivery

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"rock/internal/controlplane/credential"
)

type Instance struct {
	UID      uuid.UUID `json:"uid"`
	Name     string    `json:"name"`
	Node     string    `json:"node"`
	Digest   string    `json:"digest"`
	Phase    string    `json:"phase"`
	Ready    bool      `json:"ready"`
	Restarts int       `json:"restarts"`
}

type RuntimeEvent struct {
	ID          int64           `gorm:"primaryKey" json:"id"`
	TeamID      uuid.UUID       `json:"-"`
	BindingID   uuid.UUID       `json:"binding_id"`
	Generation  int64           `json:"generation"`
	Health      string          `json:"health"`
	Reason      string          `json:"reason,omitempty"`
	SampledAt   time.Time       `json:"sampled_at"`
	Snapshot    json.RawMessage `gorm:"type:json" json:"snapshot,omitempty"`
	HasSnapshot bool            `gorm:"->;-:migration" json:"has_snapshot,omitempty"`
}

type Overview struct {
	EnvironmentID uuid.UUID    `json:"environment_id"`
	Environment   string       `json:"environment"`
	Protection    string       `json:"protection"`
	AccessLevel   string       `json:"access_level"`
	BindingID     *uuid.UUID   `json:"binding_id,omitempty"`
	Application   string       `json:"application"`
	ApplicationID *uuid.UUID   `json:"application_id,omitempty"`
	Namespace     string       `json:"namespace"`
	Target        string       `json:"target"`
	Generation    int64        `json:"generation"`
	Revision      int          `json:"revision"`
	Status        string       `json:"status"`
	ConfigVersion int          `json:"config_version"`
	DeploymentID  *uuid.UUID   `json:"deployment_id,omitempty"`
	ReleaseID     *uuid.UUID   `json:"release_id,omitempty"`
	Mode          string       `json:"mode,omitempty"`
	Runtime       RuntimeState `gorm:"-" json:"runtime"`
	Sample        []byte       `json:"-"`
}

type RuntimeComponent struct {
	Name      string     `json:"name"`
	Image     string     `json:"image"`
	Health    string     `json:"health"`
	Desired   int        `json:"desired"`
	Ready     int        `json:"ready"`
	Instances []Instance `json:"instances"`
}

type RuntimeState struct {
	Health      string             `json:"health"`
	LastSuccess *time.Time         `json:"last_success_at,omitempty"`
	LastAttempt *time.Time         `json:"last_attempt_at,omitempty"`
	Error       string             `json:"error,omitempty"`
	Components  []RuntimeComponent `json:"components,omitempty"`
}

func (s RuntimeState) At(now time.Time) RuntimeState {
	switch {
	case s.Error != "" || s.LastSuccess == nil:
		s.Health = "unknown"
	case now.Before(*s.LastSuccess) || now.Sub(*s.LastSuccess) >= 90*time.Second:
		s.Health = "unknown"
		s.Error = "STALE"
	}
	return s
}

func (c *RuntimeComponent) evaluate(dep, service Change) {
	_, expected, _ := strings.Cut(c.Image, "@")
	proven := expected != ""
	failed := false
	active := 0
	for _, pod := range c.Instances {
		if pod.Phase == "Terminating" {
			continue
		}
		active++
		if pod.Ready {
			c.Ready++
		}
		proven = proven && pod.Digest == expected
		failed = failed || pod.Phase == "Failed"
	}
	switch {
	case dep.Action != "unchanged" || service.Action != "unchanged":
		c.Health = "drifted"
	case dep.Failed || failed:
		c.Health = "degraded"
	case dep.Rolling:
		c.Health = "progressing"
	case !dep.Ready || c.Ready != c.Desired || active != c.Desired:
		c.Health = "degraded"
	// A platform-specific digest may belong to a multi-arch index. Don't infer equivalence.
	case !proven:
		c.Health = "unknown"
	// Deployment rollout counters can settle before a replaced Pod exits.
	case active != len(c.Instances):
		c.Health = "progressing"
	default:
		c.Health = "healthy"
	}
}

type runtimeObject struct {
	Metadata struct {
		Name, Namespace string
		UID             uuid.UUID
		Labels          map[string]string
		OwnerReferences []struct {
			Kind       string
			UID        uuid.UUID
			Controller bool
		}
		DeletionTimestamp *string
	}
	Spec   struct{ NodeName string }
	Status struct {
		Phase             string
		Conditions        []struct{ Type, Status string }
		ContainerStatuses []struct {
			Name, ImageID string
			Ready         bool
			RestartCount  int
		}
	}
}

func (o runtimeObject) owner(b Binding, kind string) uuid.UUID {
	m := o.Metadata
	if m.Namespace != b.Namespace || m.UID == uuid.Nil || m.Labels["rock.dev/binding-id"] != b.ID.String() || m.Labels["rock.dev/team-id"] != b.TeamID.String() {
		return uuid.Nil
	}
	for _, ref := range m.OwnerReferences {
		if ref.Kind == kind && ref.Controller {
			return ref.UID
		}
	}
	return uuid.Nil
}

func listRuntime(ctx context.Context, client *http.Client, base, path, kind string, b Binding, token []byte) ([]runtimeObject, error) {
	q := url.Values{"labelSelector": {"rock.dev/binding-id=" + b.ID.String() + ",rock.dev/team-id=" + b.TeamID.String()}, "limit": {"100"}}
	var result []runtimeObject
	for page := 0; page < 32; page++ {
		req, err := http.NewRequestWithContext(ctx, "GET", base+path+"?"+q.Encode(), nil)
		if err != nil {
			return nil, credential.ErrClusterUnavailable
		}
		req.Header.Set("Authorization", "Bearer "+string(token))
		res, err := client.Do(req)
		if err != nil {
			return nil, credential.ErrClusterUnavailable
		}
		const maxBytes = 8 << 20
		raw, err := io.ReadAll(io.LimitReader(res.Body, maxBytes+1))
		res.Body.Close()
		var list struct {
			Kind     string
			Metadata struct{ Continue string }
			Items    []runtimeObject
		}
		if err != nil || len(raw) > maxBytes || res.StatusCode != 200 || json.Unmarshal(raw, &list) != nil || list.Kind != kind+"List" || list.Items == nil || len(list.Items) > 100 {
			return nil, credential.ErrClusterUnavailable
		}
		result = append(result, list.Items...)
		if list.Metadata.Continue == "" {
			return result, nil
		}
		q.Set("continue", list.Metadata.Continue)
	}
	return nil, credential.ErrClusterUnavailable
}

var imageDigest = regexp.MustCompile(`(?:^|@|://)(sha256:[a-f0-9]{64})$`)

func (p Plan) Observe(ctx context.Context, cfg credential.KubeConfig, token []byte) (RuntimeState, error) {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	p.Components = append([]PlannedComponent(nil), p.Components...)
	if err := p.Inspect(ctx, cfg, token); err != nil {
		return RuntimeState{}, err
	}
	client, err := cfg.Client()
	if err != nil {
		return RuntimeState{}, err
	}
	defer client.CloseIdleConnections()
	b := p.Binding
	base := strings.TrimRight(cfg.Endpoint, "/")
	sets, err := listRuntime(ctx, client, base, "/apis/apps/v1/namespaces/"+b.Namespace+"/replicasets", "ReplicaSet", b, token)
	if err != nil {
		return RuntimeState{}, err
	}
	pods, err := listRuntime(ctx, client, base, "/api/v1/namespaces/"+b.Namespace+"/pods", "Pod", b, token)
	if err != nil {
		return RuntimeState{}, err
	}
	// Names and labels are insufficient: follow controller UIDs from Pod to ReplicaSet to Deployment.
	parents := map[uuid.UUID]string{}
	for _, rs := range sets {
		owner := rs.owner(b, "Deployment")
		if owner == uuid.Nil {
			continue
		}
		for _, c := range p.Components {
			if c.Changes[0].UID == owner.String() && rs.Metadata.Labels["rock.dev/component-id"] == c.ID.String() {
				parents[rs.Metadata.UID] = c.ID.String()
			}
		}
	}
	instances := map[string][]Instance{}
	for _, pod := range pods {
		key := parents[pod.owner(b, "ReplicaSet")]
		if key == "" || key != pod.Metadata.Labels["rock.dev/component-id"] {
			continue
		}
		inst := Instance{UID: pod.Metadata.UID, Name: pod.Metadata.Name, Node: pod.Spec.NodeName, Phase: pod.Status.Phase}
		ready := false
		for _, condition := range pod.Status.Conditions {
			if condition.Type == "Ready" {
				ready = condition.Status == "True"
			}
		}
		for _, container := range pod.Status.ContainerStatuses {
			if container.Name != "app" {
				continue
			}
			inst.Ready = ready && container.Ready && pod.Metadata.DeletionTimestamp == nil && inst.Phase == "Running"
			inst.Restarts = container.RestartCount
			if match := imageDigest.FindStringSubmatch(container.ImageID); match != nil {
				inst.Digest = match[1]
			}
		}
		if pod.Metadata.DeletionTimestamp != nil {
			inst.Phase = "Terminating"
		}
		instances[key] = append(instances[key], inst)
	}
	result := RuntimeState{Health: "healthy"}
	severity := map[string]int{"healthy": 0, "progressing": 1, "unknown": 2, "degraded": 3, "drifted": 4}
	for _, c := range p.Components {
		comp := RuntimeComponent{Name: c.Name, Image: c.Image, Desired: p.Resources.Replicas, Instances: instances[c.ID.String()]}
		sort.Slice(comp.Instances, func(i, j int) bool { return comp.Instances[i].Name < comp.Instances[j].Name })
		comp.evaluate(c.Changes[0], c.Changes[1])
		if severity[comp.Health] > severity[result.Health] {
			result.Health = comp.Health
		}
		result.Components = append(result.Components, comp)
	}
	return result, nil
}
