package projectci

import (
	"errors"
	"io"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

type WorkflowDefinition struct {
	Version    int       `json:"version" gorm:"default:1"`
	TeamID     string    `json:"-"`
	Name       string    `json:"name"`
	Entrypoint string    `json:"entrypoint"`
	Manifest   string    `json:"yaml,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
}

var workflowName = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N} ._-]{0,252}$`)

func ParseWorkflowDefinition(name, raw string) (WorkflowDefinition, error) {
	var result WorkflowDefinition
	name = strings.TrimSpace(name)
	if !workflowName.MatchString(name) {
		return result, errors.New("请输入有效的工作流名称，支持中文、英文、数字、空格、点、下划线和短横线")
	}
	if len(raw) > 256*1024 {
		return result, errors.New("YAML 文件最大为 256 KiB")
	}
	var resource struct {
		APIVersion string `yaml:"apiVersion"`
		Kind       string
		Spec       struct {
			Entrypoint          string
			Templates           []struct{ Name string }
			WorkflowTemplateRef struct{ Name string } `yaml:"workflowTemplateRef"`
		}
	}
	decoder := yaml.NewDecoder(strings.NewReader(raw))
	if decoder.Decode(&resource) != nil || decoder.Decode(new(yaml.Node)) != io.EOF {
		return result, errors.New("请输入单个有效的 YAML 文档")
	}
	if resource.APIVersion != "argoproj.io/v1alpha1" || resource.Kind != "Workflow" {
		return result, errors.New("资源必须是 argoproj.io/v1alpha1 的 Workflow")
	}
	entry := resource.Spec.Entrypoint
	if ref := resource.Spec.WorkflowTemplateRef.Name; ref != "" {
		if entry == "" {
			entry = ref
		}
	} else {
		found := false
		for _, t := range resource.Spec.Templates {
			if entry != "" && t.Name == entry {
				found = true
				break
			}
		}
		if !found {
			return result, errors.New("spec.entrypoint 必须对应一个模板名称")
		}
	}
	if len(entry) > 253 {
		return result, errors.New("执行入口名称过长")
	}
	return WorkflowDefinition{Name: name, Entrypoint: entry, Manifest: raw}, nil
}
