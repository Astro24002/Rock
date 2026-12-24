package resources

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/google/uuid"
	"gopkg.in/yaml.v3"
)

// Read the live object, not the reduced list row. Never return the original JSON.
func (r *Reader) ManifestYAML(ctx context.Context, team uuid.UUID, ns, kind, name string, uid uuid.UUID) (string, error) {
	group := workloadGroups[kind]
	if group == "" {
		group = infrastructureGroups[kind]
	}
	if group == "" || !validObjectName(name) || uid == uuid.Nil {
		return "", ErrKind
	}
	return withNamespaceRead(ctx, r, team, ns, func(ctx context.Context, c *connection) (string, error) {
		var raw json.RawMessage
		if err := c.get(ctx, group+"/namespaces/"+ns+"/"+kind+"/"+name, "application/json", &raw); err != nil {
			return "", err
		}
		defer clear(raw)
		// Decode the validated JSON with YAML's integer handling to preserve int64s.
		var doc objectMap
		if yaml.Unmarshal(raw, &doc) != nil {
			return "", ErrUnavailable
		}
		objectKind, _ := doc["kind"].(string)
		expected := resourceKinds[objectKind]
		meta := child(doc, "metadata")
		if expected.path != kind || doc["apiVersion"] != expected.version || meta["name"] != name || meta["namespace"] != ns || meta["uid"] != uid.String() {
			return "", ErrChanged
		}
		delete(meta, "managedFields")
		if kind == "secrets" {
			// Annotations such as kubectl's last-applied configuration can contain a
			// second copy of the entire Secret, including plaintext stringData.
			delete(meta, "annotations")
			for _, field := range []string{"data", "stringData"} {
				if doc[field] == nil {
					continue
				}
				values := child(doc, field)
				if values == nil {
					return "", ErrUnavailable
				}
				for key := range values {
					values[key] = "[redacted]"
				}
			}
		}
		var output strings.Builder
		encoder := yaml.NewEncoder(&output)
		encoder.SetIndent(2)
		if encoder.Encode(doc) != nil || encoder.Close() != nil {
			return "", ErrUnavailable
		}
		return output.String(), nil
	})
}
