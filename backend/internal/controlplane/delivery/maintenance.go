package delivery

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"

	"rock/internal/controlplane/credential"
)

func (p Plan) maintenanceField() string {
	m := p.Maintenance
	if m == nil || p.RestoreFrom != nil || !p.Resources.Valid() || m.BeforeReplicas < 1 || m.BeforeReplicas > 100 {
		return ""
	}
	switch {
	case m.Action == "restart" && m.BeforeReplicas == p.Resources.Replicas:
		return "restart"
	case m.Action == "scale" && m.BeforeReplicas != p.Resources.Replicas:
		return "replicas"
	}
	return ""
}

// Only unsent Deployments must match the before-state. Once an intent exists
// the worker compares the live object directly to the after-state instead.
func (p Plan) maintenanceUpdate(d Change) (Change, error) {
	if d.replicaManaged {
		return Change{}, ErrReplicaManaged
	}
	field := p.maintenanceField()
	if field == "" || d.Kind != "Deployment" || !d.Ready || d.replicas != p.Maintenance.BeforeReplicas {
		return Change{}, ErrConflict
	}
	if field == "restart" && d.Action != "unchanged" || field == "replicas" && (d.Action != "update" || !slices.Equal(d.Fields, []string{"replicas"})) {
		return Change{}, ErrConflict
	}
	d.Action, d.Fields = "update", []string{field}
	return d, nil
}

func (p *Plan) InspectMaintenance(ctx context.Context, cfg credential.KubeConfig, token []byte) error {
	if p.maintenanceField() == "" {
		return ErrInvalid
	}
	live := *p
	live.Components = slices.Clone(p.Components)
	if err := live.inspect(ctx, cfg, token, true); err != nil {
		return err
	}
	for _, c := range live.Components {
		if c.Changes[1].Action != "unchanged" {
			return ErrConflict
		}
		d, err := p.maintenanceUpdate(c.Changes[0])
		if err != nil {
			return err
		}
		c.Changes[0] = d
	}
	p.Components = live.Components
	return nil
}

const directManager = "rock-direct"

type managedField struct {
	Manager, Subresource string
	FieldsV1             struct {
		Spec     map[string]json.RawMessage `json:"f:spec"`
		Metadata struct {
			Labels map[string]json.RawMessage `json:"f:labels"`
		} `json:"f:metadata"`
	}
}

func (f managedField) delegatedReplicas() bool {
	if f.Subresource == "scale" {
		return true
	}
	if _, owns := f.FieldsV1.Spec["f:replicas"]; !owns || f.Manager == directManager {
		return false
	}
	// Older Direct creates used Go's default user agent. Only recognize that
	// legacy owner when the same entry also owns the binding label.
	_, binding := f.FieldsV1.Metadata.Labels["f:rock.dev/binding-id"]
	return f.Manager != "Go-http-client" || !binding
}

// HPAs need not carry any Rock labels. Reject incomplete namespace scans
// rather than treating an unseen target as safe to write.
func (p Plan) checkAutoscalers(ctx context.Context, client *http.Client, cfg credential.KubeConfig, token []byte) error {
	targets := make(map[string]bool)
	for _, c := range p.Components {
		d := c.Changes[0]
		if p.Maintenance != nil || d.Action == "update" && slices.Contains(d.Fields, "replicas") {
			if d.replicaManaged {
				return ErrReplicaManaged
			}
			targets[c.Name] = true
		}
	}
	if len(targets) == 0 {
		return nil
	}
	path := "/apis/autoscaling/v2/namespaces/" + cfg.Namespace + "/horizontalpodautoscalers?limit=100"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(cfg.Endpoint, "/")+path, nil)
	if err != nil {
		return credential.ErrClusterUnavailable
	}
	req.Header.Set("Authorization", "Bearer "+string(token))
	resp, err := client.Do(req)
	if err != nil {
		return credential.ErrClusterUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return credential.ErrClusterUnavailable
	}
	const limit = 2 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	var list struct {
		Kind, APIVersion string
		Metadata         struct {
			Continue           string
			RemainingItemCount int
		}
		Items []struct {
			Metadata struct{ Namespace string }
			Spec     struct{ ScaleTargetRef struct{ Kind, Name string } }
		}
	}
	if err != nil || len(raw) > limit || json.Unmarshal(raw, &list) != nil || list.Kind != "HorizontalPodAutoscalerList" || list.APIVersion != "autoscaling/v2" || list.Items == nil || len(list.Items) > 100 || list.Metadata.Continue != "" || list.Metadata.RemainingItemCount != 0 {
		return credential.ErrClusterUnavailable
	}
	for _, hpa := range list.Items {
		ref := hpa.Spec.ScaleTargetRef
		if hpa.Metadata.Namespace != cfg.Namespace || ref.Name == "" || ref.Kind == "" {
			return credential.ErrClusterUnavailable
		}
		if strings.EqualFold(ref.Kind, "Deployment") && targets[ref.Name] {
			return ErrReplicaManaged
		}
	}
	return nil
}
