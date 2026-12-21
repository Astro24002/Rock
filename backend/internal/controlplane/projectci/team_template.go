package projectci

import (
	"encoding/json"
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"
)

func TeamTemplateName(ref string) (string, bool) { return strings.CutPrefix(ref, "team/") }

func ValidCIReference(ref string) bool {
	if name, ok := TeamTemplateName(ref); ok {
		return workflowName.MatchString(name) && strings.TrimSpace(name) == name
	}
	return false
}

type RunParameter struct {
	Name    string  `json:"name"`
	Default *string `json:"default,omitempty"`
}

func (d WorkflowDefinition) RunParameters() ([]RunParameter, error) {
	var doc struct {
		Spec struct {
			Arguments struct {
				Parameters []struct {
					Name      string
					Value     *string
					Default   *string
					ValueFrom *yaml.Node `yaml:"valueFrom"`
				}
			}
		}
	}
	if err := yaml.Unmarshal([]byte(d.Manifest), &doc); err != nil {
		return nil, ErrTemplateInvalid
	}
	params := []RunParameter{}
	for _, p := range doc.Spec.Arguments.Parameters {
		switch p.Name {
		case GitSecretParam, RegistrySecretParam:
			continue
		case "repository", "commit", "branch", "run_id", "git-repo-url", "git-revision", "registry", "registry-namespace", "build-script-relative-path", "extra-env-configmap-name", "image-version-add-git-hash":
			continue
		}
		if p.ValueFrom != nil {
			continue
		}
		value := p.Value
		if value == nil {
			value = p.Default
		}
		params = append(params, RunParameter{p.Name, value})
	}
	return params, nil
}

func (d WorkflowDefinition) Bind(c *Config, values map[string]string, require bool) error {
	fields, err := d.RunParameters()
	if err != nil {
		return err
	}
	resolved := map[string]string{}
	for _, field := range fields {
		value, ok := values[field.Name]
		if !ok && field.Default != nil {
			value = *field.Default
			ok = true
		}
		if require && field.Default == nil && (!ok || value == "") {
			return &TemplateError{Message: "缺少工作流参数 " + field.Name}
		}
		if !ok && !require {
			value = "<运行时填写>"
		}
		resolved[field.Name] = value
	}
	for name := range values {
		if _, ok := resolved[name]; !ok {
			return &TemplateError{Message: "未声明工作流参数 " + name}
		}
	}
	c.Parameters, c.Manifest, c.DefinitionVersion = resolved, d.Manifest, d.Version
	if require {
		template, err := localTemplate(*c)
		if err != nil {
			return err
		}
		if err := applyEnvironment(template.Spec, Run{Configuration: *c}); err != nil {
			return err
		}
		return validateTemplateCredentials(template.Spec)
	}
	return nil
}

func localTemplate(c Config) (argoWorkflow, error) {
	var doc map[string]any
	var t argoWorkflow
	if err := yaml.Unmarshal([]byte(c.Manifest), &doc); err != nil {
		return t, ErrTemplateInvalid
	}
	data, err := json.Marshal(doc)
	if err != nil || json.Unmarshal(data, &t) != nil || t.Spec == nil {
		return t, ErrTemplateInvalid
	}
	t.Metadata.UID = c.Template
	t.Metadata.ResourceVersion = fmt.Sprint(c.DefinitionVersion)
	return t, nil
}
