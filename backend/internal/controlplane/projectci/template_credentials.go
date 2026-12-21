package projectci

import (
	"encoding/json"
	"strings"
)

// Resolve simple workflow parameter references used by Git artifacts and container env.
// Argo resolves valueFrom and other dynamic expressions at execution time.
func validateTemplateCredentials(spec map[string]json.RawMessage) error {
	type parameter struct {
		Name      string
		Value     json.RawMessage
		Default   json.RawMessage
		ValueFrom json.RawMessage
	}
	type parameters struct{ Parameters []parameter }
	var args parameters
	if raw := spec["arguments"]; len(raw) > 0 && json.Unmarshal(raw, &args) != nil {
		return ErrTemplateInvalid
	}
	empty := map[string]string{}
	for _, name := range []string{GitSecretParam, RegistrySecretParam} {
		empty["{{workflow.parameters."+name+"}}"] = name
	}
	for _, p := range args.Parameters {
		v := p.Value
		if len(v) == 0 {
			v = p.Default
		}
		if (len(v) > 0 && string(v) != `""` && string(v) != "null") || len(p.ValueFrom) > 0 {
			delete(empty, "{{workflow.parameters."+p.Name+"}}")
		}
	}
	if len(empty) == 0 {
		return nil
	}
	type selector struct{ Name string }
	type container struct {
		Env []struct {
			ValueFrom struct{ SecretKeyRef selector }
		}
	}
	var templates []struct {
		Inputs struct {
			Parameters []parameter
			Artifacts  []struct {
				Git struct{ UsernameSecret, PasswordSecret, SSHPrivateKeySecret selector }
			}
		}
		Container container
		Script    container
	}
	if raw := spec["templates"]; len(raw) > 0 && json.Unmarshal(raw, &templates) != nil {
		return ErrTemplateInvalid
	}
	missing := map[string]bool{}
	for _, t := range templates {
		aliases := map[string]string{}
		for _, p := range t.Inputs.Parameters {
			var source string
			if json.Unmarshal(p.Value, &source) == nil {
				aliases["{{inputs.parameters."+p.Name+"}}"] = empty[source]
			}
		}
		check := func(ref selector) {
			if name := empty[ref.Name]; name != "" {
				missing[name] = true
			}
			if name := aliases[ref.Name]; name != "" {
				missing[name] = true
			}
		}
		for _, a := range t.Inputs.Artifacts {
			check(a.Git.UsernameSecret)
			check(a.Git.PasswordSecret)
			check(a.Git.SSHPrivateKeySecret)
		}
		for _, c := range []container{t.Container, t.Script} {
			for _, e := range c.Env {
				check(e.ValueFrom.SecretKeyRef)
			}
		}
	}
	var names []string
	for _, name := range []string{GitSecretParam, RegistrySecretParam} {
		if missing[name] {
			names = append(names, name)
		}
	}
	if len(names) > 0 {
		return &TemplateError{Message: "当前工作流引用了空的 Secret 名称，请在项目 CI 配置中选择 " + strings.Join(names, "、") + "。"}
	}
	return nil
}
