package delivery

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"rock/internal/controlplane/credential"
)

type object = map[string]any

// Updates only replace fields owned by the stateless renderer. JSON Patch tests
// prevent updating a replacement resource, including after a lost response.
func (p Plan) mutation(id uuid.UUID, c PlannedComponent, d Change) (string, any, error) {
	b := p.Binding
	if !resourceName.MatchString(c.Name) || id == uuid.Nil || !p.Resources.Valid() || c.Port < 1 || c.Port > 65535 {
		return "", nil, ErrInvalid
	}
	if p.Maintenance != nil {
		field := p.maintenanceField()
		if field == "" || d.Kind != "Deployment" || d.Action != "update" || !slices.Equal(d.Fields, []string{field}) {
			return "", nil, ErrInvalid
		}
	}
	labels := map[string]string{"rock.dev/binding-id": b.ID.String(), "rock.dev/component-id": c.ID.String(), "rock.dev/team-id": b.TeamID.String(), "rock.dev/deployment-id": id.String()}
	selector := map[string]string{"rock.dev/binding-id": b.ID.String(), "rock.dev/component-id": c.ID.String()}
	meta := object{"name": c.Name, "namespace": b.Namespace, "labels": labels}
	cpu, memory := strconv.Itoa(p.Resources.CPUMilli)+"m", strconv.Itoa(p.Resources.MemoryMi)+"Mi"
	limits := map[string]string{"cpu": cpu, "memory": memory}
	ports := []object{{"port": c.Port, "targetPort": c.Port, "protocol": "TCP"}}
	containerPorts := []object{{"containerPort": c.Port, "protocol": "TCP"}}
	var path, version string
	var spec object
	switch d.Kind {
	case "Deployment":
		version = "apps/v1"
		path = "/apis/apps/v1/namespaces/" + b.Namespace + "/deployments"
		container := object{"name": "app", "image": c.Image, "ports": containerPorts, "resources": object{"limits": limits}, "securityContext": object{"allowPrivilegeEscalation": false, "runAsNonRoot": true, "capabilities": object{"drop": []string{"ALL"}}}}
		template := object{"metadata": object{"labels": labels}, "spec": object{"automountServiceAccountToken": false, "securityContext": object{"seccompProfile": object{"type": "RuntimeDefault"}}, "containers": []object{container}}}
		spec = object{"replicas": p.Resources.Replicas, "selector": object{"matchLabels": selector}, "template": template, "strategy": object{"type": "RollingUpdate"}}
	case "Service":
		version = "v1"
		path = "/api/v1/namespaces/" + b.Namespace + "/services"
		spec = object{"type": "ClusterIP", "selector": selector, "ports": ports}
	default:
		return "", nil, ErrInvalid
	}
	if d.Action == "create" {
		return path, object{"apiVersion": version, "kind": d.Kind, "metadata": meta, "spec": spec}, nil
	}
	if d.Action != "update" || d.ResourceVersion == "" || d.UID == "" {
		return "", nil, ErrInvalid
	}
	patch := []object{{"op": "test", "path": "/metadata/uid", "value": d.UID}, {"op": "test", "path": "/metadata/resourceVersion", "value": d.ResourceVersion}, {"op": "add", "path": "/metadata/labels/rock.dev~1deployment-id", "value": id.String()}}
	set := func(path string, value any) { patch = append(patch, object{"op": "add", "path": path, "value": value}) }
	if d.Kind == "Service" {
		set("/spec/ports", ports)
	} else if p.Maintenance != nil {
		if p.Maintenance.Action == "scale" {
			set("/spec/replicas", p.Resources.Replicas)
		} else {
			set("/spec/template/metadata/labels/rock.dev~1deployment-id", id.String())
		}
	} else {
		if slices.Contains(d.Fields, "replicas") {
			set("/spec/replicas", p.Resources.Replicas)
		}
		set("/spec/template/metadata/labels/rock.dev~1deployment-id", id.String())
		set("/spec/template/spec/containers/0/image", c.Image)
		set("/spec/template/spec/containers/0/ports", containerPorts)
		set("/spec/template/spec/containers/0/resources/limits", limits)
	}
	return path + "/" + c.Name, patch, nil
}

func (p Plan) write(ctx context.Context, client *http.Client, cfg credential.KubeConfig, token []byte, id uuid.UUID, c PlannedComponent, d Change) string {
	path, body, err := p.mutation(id, c, d)
	if err != nil {
		return "REJECTED"
	}
	data, err := json.Marshal(body)
	if err != nil {
		return "REJECTED"
	}
	method, media := "POST", "application/json"
	if d.Action == "update" {
		method, media = "PATCH", "application/json-patch+json"
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(cfg.Endpoint, "/")+path+"?fieldManager="+directManager, bytes.NewReader(data))
	if err != nil {
		return "REJECTED"
	}
	req.Header.Set("Content-Type", media)
	req.Header.Set("Authorization", "Bearer "+string(token))
	resp, err := client.Do(req)
	if err != nil {
		return "UNCONFIRMED"
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case 200, 201:
		return "SUBMITTED"
	case 400, 401, 403, 404, 409, 422:
		return "REJECTED"
	default:
		return "UNCONFIRMED"
	}
}
