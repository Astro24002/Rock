package httpapi

import (
	"encoding/json"

	"github.com/google/uuid"
	"gopkg.in/yaml.v3"
	"rock/internal/controlplane/resources"
)

func configurationYAML(view resources.Configuration, ns, kind, name string, uid uuid.UUID) (map[string]string, error) {
	doc := map[string]any{"apiVersion": "v1", "kind": "ConfigMap", "metadata": map[string]string{"name": name, "namespace": ns, "uid": uid.String(), "creationTimestamp": view.Created, "resourceVersion": view.Version}, "data": view.Data}
	if kind == "secrets" {
		doc["kind"], doc["type"] = "Secret", view.Type
	} else if len(view.BinaryData) > 0 {
		doc["binaryData"] = view.BinaryData
	}
	raw, err := yaml.Marshal(doc)
	return map[string]string{"yaml": string(raw)}, err
}

// Render the already authorized list projection, never a raw Kubernetes manifest.
func resourceYAML(items any, ns, kind, name string, uid uuid.UUID) (map[string]string, error) {
	var view any
	var created string
	switch rows := items.(type) {
	case []resources.Workload:
		for _, row := range rows {
			if row.UID == uid && row.Name == name {
				view, created = row, row.Created
				break
			}
		}
	case []resources.Infrastructure:
		for _, row := range rows {
			if row.UID == uid && row.Name == name {
				view, created = row, row.Created
				break
			}
		}
	}
	if view == nil {
		return nil, resources.ErrChanged
	}
	types := map[string]string{"deployments": "Deployment", "replicasets": "ReplicaSet", "daemonsets": "DaemonSet", "statefulsets": "StatefulSet", "pods": "Pod", "jobs": "Job", "cronjobs": "CronJob", "services": "Service", "ingresses": "Ingress", "persistentvolumeclaims": "PersistentVolumeClaim", "secrets": "Secret", "configmaps": "ConfigMap"}
	doc := map[string]any{"kind": types[kind], "metadata": map[string]string{"name": name, "namespace": ns, "uid": uid.String(), "creationTimestamp": created}}
	if kind != "secrets" && kind != "configmaps" {
		var fields map[string]any
		raw, err := json.Marshal(view)
		if err != nil || json.Unmarshal(raw, &fields) != nil {
			return nil, resources.ErrUnavailable
		}
		for _, key := range []string{"name", "uid", "created"} {
			delete(fields, key)
		}
		doc["summary"] = fields
	}
	raw, err := yaml.Marshal(doc)
	return map[string]string{"yaml": string(raw)}, err
}
