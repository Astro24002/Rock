package resources

import (
	"fmt"
	"maps"
	"strconv"
	"strings"

	"github.com/distribution/reference"
)

// Compare parsed repository names, including registry ports. Changing a tag
// may clear an old digest pin, but must not silently introduce a new digest.
func sameRepositoryTagChange(before, after string) bool {
	from, err := reference.ParseNormalizedNamed(before)
	if err != nil {
		return false
	}
	to, err := reference.ParseNormalizedNamed(after)
	if err != nil || from.Name() != to.Name() {
		return false
	}
	if _, pinned := to.(reference.Digested); pinned {
		return false
	}
	tag, ok := to.(reference.Tagged)
	old, hadTag := from.(reference.Tagged)
	return ok && (!hadTag || tag.Tag() != old.Tag())
}

// Paths and array indices come only from the current, version-pinned object.
type EditSection struct {
	Key    string            `json:"key"`
	Target string            `json:"target,omitempty"`
	Values map[string]string `json:"values"`
	path   string
	source objectMap
}

type operation struct {
	Op    string `json:"op"`
	Path  string `json:"path"`
	Value any    `json:"value,omitempty"`
}

func objects(m objectMap, key string) []any {
	list, _ := m[key].([]any)
	return list
}

func fieldText(v any) string {
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}

func editSections(obj objectMap) []EditSection {
	spec := child(obj, "spec")
	var sections []EditSection
	switch obj["kind"] {
	case "Deployment":
		sections = append(sections, EditSection{"replicas", "", map[string]string{"replicas": fieldText(spec["replicas"])}, "/spec", spec})
		pod := child(child(spec, "template"), "spec")
		for i, entry := range objects(pod, "containers") {
			container, _ := entry.(objectMap)
			name := fieldText(container["name"])
			path := fmt.Sprintf("/spec/template/spec/containers/%d", i)
			sections = append(sections, EditSection{"image:" + name, name, map[string]string{"image": fieldText(container["image"])}, path, container})
			values := map[string]string{}
			for _, group := range []string{"requests", "limits"} {
				for _, k := range []string{"cpu", "memory"} {
					values[group+"."+k] = fieldText(child(child(container, "resources"), group)[k])
				}
			}
			sections = append(sections, EditSection{"resources:" + name, name, values, path, container})
		}
	case "Service":
		if spec["type"] != "ClusterIP" {
			return nil
		}
		for i, entry := range objects(spec, "ports") {
			port, _ := entry.(objectMap)
			label := strings.TrimSpace(fmt.Sprintf("%s %v/%v", fieldText(port["name"]), port["port"], port["protocol"]))
			sections = append(sections, EditSection{fmt.Sprintf("port:%d", i), label, map[string]string{"port": fieldText(port["port"]), "targetPort": fieldText(port["targetPort"])}, fmt.Sprintf("/spec/ports/%d", i), port})
		}
	case "Ingress":
		for i, entry := range objects(spec, "rules") {
			rule, _ := entry.(objectMap)
			for j, p := range objects(child(rule, "http"), "paths") {
				path, _ := p.(objectMap)
				service := child(child(path, "backend"), "service")
				if service == nil {
					continue
				}
				port := child(service, "port")
				values := map[string]string{"path": fieldText(path["path"]), "pathType": fieldText(path["pathType"]), "service": fieldText(service["name"]), "servicePort": fieldText(port["number"]) + fieldText(port["name"])}
				sections = append(sections, EditSection{fmt.Sprintf("route:%d:%d", i, j), fieldText(rule["host"]) + values["path"], values, fmt.Sprintf("/spec/rules/%d/http/paths/%d", i, j), path})
			}
		}
	}
	return sections
}

func sectionIndex(obj objectMap) map[string]EditSection {
	index := map[string]EditSection{}
	for _, section := range editSections(obj) {
		index[section.Key] = section
	}
	return index
}

func portValue(s string) any {
	n, err := strconv.Atoi(s)
	if err == nil {
		return n
	}
	return s
}

func (s EditSection) changes(input map[string]string) ([]operation, error) {
	if len(input) == 0 {
		return nil, ErrKind
	}
	values := maps.Clone(s.Values)
	for key, v := range input {
		if _, ok := values[key]; !ok || len(v) > 2048 || strings.TrimSpace(v) != v {
			return nil, ErrKind
		}
		values[key] = v
	}
	var ops []operation
	add := func(key, path string, value any) {
		if values[key] != s.Values[key] {
			ops = append(ops, operation{"add", s.path + "/" + path, value})
		}
	}
	kind, _, _ := strings.Cut(s.Key, ":")
	switch kind {
	case "replicas":
		n, err := strconv.ParseUint(values["replicas"], 10, 31)
		if err != nil {
			return nil, ErrKind
		}
		add("replicas", "replicas", n)
	case "image":
		if _, err := reference.ParseNormalizedNamed(values["image"]); err != nil {
			return nil, ErrKind
		}
		add("image", "image", values["image"])
	case "resources":
		resources := child(s.source, "resources")
		base := s.path + "/resources"
		if resources == nil {
			ops = append(ops, operation{"add", base, objectMap{}})
		}
		for _, group := range []string{"requests", "limits"} {
			missing := child(resources, group) == nil
			for _, key := range []string{"cpu", "memory"} {
				k := group + "." + key
				if values[k] == s.Values[k] {
					continue
				}
				if missing {
					ops = append(ops, operation{"add", base + "/" + group, objectMap{}})
					missing = false
				}
				if values[k] == "" {
					ops = append(ops, operation{Op: "remove", Path: base + "/" + group + "/" + key})
				} else {
					add(k, "resources/"+group+"/"+key, values[k])
				}
			}
		}
	case "port":
		n, err := strconv.Atoi(values["port"])
		if err != nil || n < 1 || n > 65535 || values["targetPort"] == "" {
			return nil, ErrKind
		}
		add("port", "port", n)
		add("targetPort", "targetPort", portValue(values["targetPort"]))
	case "route":
		if !namespaceName.MatchString(values["service"]) || len(values["service"]) > 63 || values["servicePort"] == "" {
			return nil, ErrKind
		}
		add("path", "path", values["path"])
		add("pathType", "pathType", values["pathType"])
		add("service", "backend/service/name", values["service"])
		port := portValue(values["servicePort"])
		field := "name"
		if _, ok := port.(int); ok {
			field = "number"
		}
		add("servicePort", "backend/service/port", objectMap{field: port})
	}
	if len(ops) == 0 || maps.Equal(s.Values, values) {
		return nil, ErrNoChange
	}
	return ops, nil
}
