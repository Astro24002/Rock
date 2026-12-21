package httpapi

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gopkg.in/yaml.v3"
	"gorm.io/gorm"
	"rock/internal/controlplane/projectci"
)

func (h handlers) workflowStoreReady(c *gin.Context) bool {
	c.Header("Cache-Control", "no-store")
	if h.projectCIQueries == nil {
		writeError(c, 503, "UNAVAILABLE", "工作流服务不可用")
		return false
	}
	return true
}

func (h handlers) listWorkflowDefinitions(c *gin.Context) {
	if !h.workflowStoreReady(c) {
		return
	}
	rows, err := h.projectCIQueries.ListWorkflowDefinitions(c.Request.Context(), *scopeFrom(c).ActiveTeamID)
	if err != nil {
		writeError(c, 503, "UNAVAILABLE", "读取工作流列表失败")
		return
	}
	writeSuccess(c, 200, rows)
}

func (h handlers) readWorkflowDefinition(c *gin.Context) {
	if !h.workflowStoreReady(c) {
		return
	}
	row, err := h.projectCIQueries.WorkflowDefinition(c.Request.Context(), *scopeFrom(c).ActiveTeamID, c.Param("name"))
	if errors.Is(err, gorm.ErrRecordNotFound) {
		writeError(c, 404, "NOT_FOUND", "工作流不存在")
		return
	}
	if err != nil {
		writeError(c, 503, "UNAVAILABLE", "读取工作流失败")
		return
	}
	if c.Query("view") == "sections" {
		var fields map[string]yaml.Node
		if err := yaml.Unmarshal([]byte(row.Manifest), &fields); err != nil {
			writeError(c, 422, "INVALID_WORKFLOW", "无法解析已保存的工作流 YAML")
			return
		}
		sections := map[string]string{"manifest": row.Manifest}
		for _, key := range []string{"metadata", "spec"} {
			node := fields[key]
			raw, err := yaml.Marshal(map[string]*yaml.Node{key: &node})
			if err != nil {
				writeError(c, 422, "INVALID_WORKFLOW", "无法读取工作流字段")
				return
			}
			sections[key] = string(raw)
		}
		writeSuccess(c, 200, sections)
		return
	}
	writeSuccess(c, 200, row)
}

func (h handlers) createWorkflowDefinition(c *gin.Context) {
	if !h.workflowStoreReady(c) {
		return
	}
	var input struct {
		Name   string `json:"name"`
		YAML   string `json:"yaml"`
		Manual *struct {
			Name       string   `json:"name"`
			Entrypoint string   `json:"entrypoint"`
			Image      string   `json:"image"`
			Command    []string `json:"command"`
			Args       []string `json:"args"`
		} `json:"manual"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 2<<20)
	if decodeCommand(c, &input) != nil || (input.Manual != nil) == (input.YAML != "") {
		writeError(c, 400, "INVALID_WORKFLOW", "请选择一种创建方式并填写配置")
		return
	}
	if m := input.Manual; m != nil {
		if !projectci.ValidTemplate(m.Entrypoint) || strings.TrimSpace(m.Image) == "" {
			writeError(c, 400, "INVALID_WORKFLOW", "请填写有效的入口名称和容器镜像")
			return
		}
		container := gin.H{"image": strings.TrimSpace(m.Image)}
		if len(m.Command) > 0 {
			container["command"] = m.Command
		}
		if len(m.Args) > 0 {
			container["args"] = m.Args
		}
		if input.Name == "" {
			input.Name = m.Name
		}
		doc := gin.H{"apiVersion": "argoproj.io/v1alpha1", "kind": "Workflow", "metadata": gin.H{}, "spec": gin.H{"entrypoint": m.Entrypoint, "templates": []gin.H{{"name": m.Entrypoint, "container": container}}}}
		raw, err := yaml.Marshal(doc)
		if err != nil {
			writeError(c, 400, "INVALID_WORKFLOW", "生成 YAML 失败")
			return
		}
		input.YAML = string(raw)
	}
	record, err := projectci.ParseWorkflowDefinition(input.Name, input.YAML)
	if err != nil {
		writeError(c, 400, "INVALID_WORKFLOW", err.Error())
		return
	}
	record.TeamID = scopeFrom(c).ActiveTeamID.String()
	record.CreatedAt = time.Now().UTC()
	record.Version = 1
	err = h.projectCIQueries.CreateWorkflowDefinition(c.Request.Context(), record)
	if errors.Is(err, projectci.ErrConflict) {
		writeError(c, 409, "CONFLICT", "当前团队已存在同名工作流")
		return
	}
	if err != nil {
		writeError(c, 503, "UNAVAILABLE", "保存工作流失败")
		return
	}
	record.Manifest = ""
	writeSuccess(c, 201, record)
}

func (h handlers) updateWorkflowDefinition(c *gin.Context) {
	if !h.workflowStoreReady(c) {
		return
	}
	var input struct {
		Name    *string `json:"name"`
		YAML    string  `json:"yaml"`
		Version int     `json:"expected_version"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 2<<20)
	if decodeCommand(c, &input) != nil || input.Version < 1 {
		writeError(c, 400, "INVALID_WORKFLOW", "请提供 Workflow YAML 和配置版本")
		return
	}
	name := c.Param("name")
	if input.Name != nil {
		name = *input.Name
	}
	record, err := projectci.ParseWorkflowDefinition(name, input.YAML)
	if err != nil {
		writeError(c, 400, "INVALID_WORKFLOW", err.Error())
		return
	}
	record.TeamID = scopeFrom(c).ActiveTeamID.String()
	err = h.projectCIQueries.UpdateWorkflowDefinition(c.Request.Context(), c.Param("name"), input.Version, record)
	if errors.Is(err, projectci.ErrConflict) {
		writeError(c, 409, "CONFLICT", "工作流名称已被使用或版本已变更，请核对名称或重新打开编辑")
		return
	}
	if err != nil {
		writeError(c, 503, "UNAVAILABLE", "保存工作流失败")
		return
	}
	writeSuccess(c, 200, gin.H{"name": record.Name, "version": input.Version + 1})
}
