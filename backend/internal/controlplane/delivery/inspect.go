package delivery

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"rock/internal/controlplane/credential"
)

type Change struct {
	Kind               string   `json:"kind"`
	Action             string   `json:"action"`
	Fields             []string `json:"fields,omitempty"`
	UID                string   `json:"uid,omitempty"`
	ResourceVersion    string   `json:"resource_version,omitempty"`
	LastDeployment     string   `json:"last_deployment,omitempty"`
	TemplateDeployment string   `json:"template_deployment,omitempty"`
	Ready              bool     `json:"-"`
	Rolling            bool     `json:"-"`
	Failed             bool     `json:"-"`
	replicas           int
	replicaManaged     bool
}

// Read only managed fields. Raw specs, annotations and environment variables must not enter the plan.
type liveObject struct {
	Kind     string
	Metadata struct {
		Name, Namespace, ResourceVersion string
		UID                              uuid.UUID
		Generation                       int64
		Labels, Annotations              map[string]string
		ManagedFields                    []managedField
		DeletionTimestamp                *string
		OwnerReferences                  []json.RawMessage
	}
	Status struct {
		Conditions                                                                       []struct{ Type, Status, Reason string }
		ObservedGeneration                                                               int64
		Replicas, UpdatedReplicas, ReadyReplicas, AvailableReplicas, UnavailableReplicas int
	}
	Spec struct {
		Replicas int
		Paused   bool
		Type     string
		Selector json.RawMessage
		Ports    []struct {
			Port       int
			TargetPort json.RawMessage
			Protocol   string
		}
		Template struct {
			Metadata struct{ Labels map[string]string }
			Spec     struct {
				Containers []struct {
					Name, Image string
					Ports       []struct {
						ContainerPort int
						Protocol      string
					}
					Resources struct{ Limits map[string]string }
				}
			}
		}
	}
}

var resourceName = regexp.MustCompile(`^[a-z][a-z0-9-]{0,61}[a-z0-9]$`)

func (p *Plan) Inspect(ctx context.Context, cfg credential.KubeConfig, token []byte) error {
	return p.inspect(ctx, cfg, token, false)
}

// InspectDirect is for ordinary write previews and submissions, not runtime reads.
func (p *Plan) InspectDirect(ctx context.Context, cfg credential.KubeConfig, token []byte) error {
	if p.Maintenance != nil {
		return ErrInvalid
	}
	return p.inspect(ctx, cfg, token, true)
}

func (p *Plan) inspect(ctx context.Context, cfg credential.KubeConfig, token []byte, preview bool) error {
	b := p.Binding
	if cfg.Namespace != b.Namespace || cfg.Version != p.TargetVersion || len(p.Components) == 0 {
		return ErrConflict
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	for _, ns := range []struct {
		name string
		uid  uuid.UUID
	}{{"kube-system", b.ClusterUID}, {b.Namespace, b.NamespaceUID}} {
		id, err := credential.NamespaceUID(ctx, cfg, token, ns.name)
		if err != nil {
			return err
		}
		if id != ns.uid {
			return ErrConflict
		}
	}
	client, err := cfg.Client()
	if err != nil {
		return err
	}
	defer client.CloseIdleConnections()
	base := strings.TrimRight(cfg.Endpoint, "/")
	for i, c := range p.Components {
		if !resourceName.MatchString(c.Name) {
			return ErrInvalid
		}
		changes := make([]Change, 0, 2)
		for _, resource := range []struct{ kind, path string }{{"Deployment", "/apis/apps/v1/namespaces/" + b.Namespace + "/deployments/"}, {"Service", "/api/v1/namespaces/" + b.Namespace + "/services/"}} {
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+resource.path+c.Name, nil)
			if err != nil {
				return credential.ErrClusterUnavailable
			}
			req.Header.Set("Authorization", "Bearer "+string(token))
			change, err := p.inspectObject(client, req, c, resource.kind)
			if err != nil {
				return err
			}
			changes = append(changes, change)
		}
		p.Components[i].Changes = changes
	}
	if preview {
		return p.checkAutoscalers(ctx, client, cfg, token)
	}
	return nil
}

func (p Plan) inspectObject(client *http.Client, req *http.Request, c PlannedComponent, kind string) (Change, error) {
	var change Change
	resp, err := client.Do(req)
	if err != nil {
		return change, credential.ErrClusterUnavailable
	}
	defer resp.Body.Close()
	const limit = 2 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(raw) > limit {
		return change, credential.ErrClusterUnavailable
	}
	if resp.StatusCode == 404 {
		var status struct {
			Kind, Reason string
			Details      struct{ Name string }
		}
		if json.Unmarshal(raw, &status) == nil && status.Kind == "Status" && status.Reason == "NotFound" && status.Details.Name == c.Name {
			return Change{Kind: kind, Action: "create"}, nil
		}
	}
	var obj liveObject
	if resp.StatusCode != 200 || json.Unmarshal(raw, &obj) != nil {
		return change, credential.ErrClusterUnavailable
	}
	m, b := obj.Metadata, p.Binding
	if obj.Kind != kind || m.Name != c.Name || m.Namespace != b.Namespace || m.UID == uuid.Nil || m.ResourceVersion == "" {
		return change, credential.ErrClusterUnavailable
	}
	conflict := Change{Kind: kind, Action: "conflict"}
	if m.DeletionTimestamp != nil || len(m.OwnerReferences) > 0 || m.Labels["rock.dev/binding-id"] != b.ID.String() || m.Labels["rock.dev/component-id"] != c.ID.String() || m.Labels["rock.dev/team-id"] != b.TeamID.String() {
		return conflict, nil
	}
	change = Change{Kind: kind, Action: "unchanged", UID: m.UID.String(), ResourceVersion: m.ResourceVersion}
	if id, err := uuid.Parse(m.Labels["rock.dev/deployment-id"]); err == nil {
		change.LastDeployment = id.String()
	}
	if p.Maintenance != nil {
		var owner discoveryObject
		owner.Metadata.Labels, owner.Metadata.Annotations = m.Labels, m.Annotations
		manager := m.Labels["app.kubernetes.io/managed-by"]
		if owner.manager() != "rock" || manager != "" && !strings.EqualFold(manager, "rock") || change.LastDeployment == "" || change.LastDeployment == uuid.Nil.String() {
			return conflict, nil
		}
	}
	selector := map[string]string{"rock.dev/binding-id": b.ID.String(), "rock.dev/component-id": c.ID.String()}
	different := func(field string) { change.Fields = append(change.Fields, field); change.Action = "update" }
	s := obj.Spec
	if kind == "Service" {
		var labels map[string]string
		if json.Unmarshal(s.Selector, &labels) != nil || !maps.Equal(labels, selector) || s.Type != "ClusterIP" || len(s.Ports) != 1 {
			return conflict, nil
		}
		port := s.Ports[0]
		if port.Port != c.Port || string(port.TargetPort) != strconv.Itoa(c.Port) || port.Protocol != "TCP" {
			different("port")
		}
		return change, nil
	}
	var labels struct {
		MatchLabels      map[string]string
		MatchExpressions []json.RawMessage
	}
	containers := s.Template.Spec.Containers
	if json.Unmarshal(s.Selector, &labels) != nil || !maps.Equal(labels.MatchLabels, selector) || len(labels.MatchExpressions) > 0 || len(containers) != 1 || containers[0].Name != "app" {
		return conflict, nil
	}
	app := containers[0]
	change.replicas = s.Replicas
	change.replicaManaged = slices.ContainsFunc(m.ManagedFields, managedField.delegatedReplicas)
	if p.Maintenance != nil {
		template := s.Template.Metadata.Labels
		id, err := uuid.Parse(template["rock.dev/deployment-id"])
		if s.Paused || err != nil || id == uuid.Nil || template["rock.dev/team-id"] != b.TeamID.String() || template["rock.dev/binding-id"] != b.ID.String() || template["rock.dev/component-id"] != c.ID.String() {
			return conflict, nil
		}
		change.TemplateDeployment = id.String()
	}
	status := obj.Status
	change.Rolling = status.ObservedGeneration < m.Generation || status.UpdatedReplicas < s.Replicas || status.Replicas > s.Replicas
	for _, condition := range status.Conditions {
		if condition.Type == "Progressing" && condition.Status == "False" || condition.Type == "ReplicaFailure" && condition.Status == "True" {
			change.Failed = true
		}
	}
	change.Ready = !change.Failed && m.Generation > 0 && status.ObservedGeneration == m.Generation && status.Replicas == s.Replicas && status.UpdatedReplicas == s.Replicas && status.ReadyReplicas == s.Replicas && status.AvailableReplicas == s.Replicas && status.UnavailableReplicas == 0
	if app.Image != c.Image {
		different("image")
	}
	if len(app.Ports) != 1 || app.Ports[0].ContainerPort != c.Port || app.Ports[0].Protocol != "" && app.Ports[0].Protocol != "TCP" {
		different("port")
	}
	if s.Replicas != p.Resources.Replicas {
		different("replicas")
	}
	// Integer inputs may be returned as whole cores or GiB by the API.
	cpu, memory := p.Resources.CPUMilli, p.Resources.MemoryMi
	limits := app.Resources.Limits
	if v := limits["cpu"]; v != strconv.Itoa(cpu)+"m" && !(cpu%1000 == 0 && v == strconv.Itoa(cpu/1000)) {
		different("cpu")
	}
	if v := limits["memory"]; v != strconv.Itoa(memory)+"Mi" && !(memory%1024 == 0 && v == strconv.Itoa(memory/1024)+"Gi") {
		different("memory")
	}
	return change, nil
}
