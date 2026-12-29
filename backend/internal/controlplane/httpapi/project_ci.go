package httpapi

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strconv"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"rock/internal/controlplane/artifact"
	"rock/internal/controlplane/command"
	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/delivery"
	"rock/internal/controlplane/operation"
	"rock/internal/controlplane/project"
	"rock/internal/controlplane/projectci"
	"rock/internal/controlplane/verification"
)

type ProjectCIQueries interface {
	ProjectOrigins(context.Context, artifact.Query) (artifact.Detail, error)
	FindVerification(context.Context, uuid.UUID, uuid.UUID) (verification.Record, error)
	ListArtifacts(context.Context, artifact.Query) (artifact.Page, error)
	ArtifactDetail(context.Context, artifact.Query) (artifact.Detail, error)
	projectci.SecretRefReader
	SaveCISecretRef(context.Context, projectci.SecretRef) error
	DeleteCISecretRef(context.Context, projectci.SecretRef) error
	RenameCISecretRef(context.Context, projectci.SecretRef, string) error
	CIRegistryNamespace(context.Context, uuid.UUID) (string, error)
	ListWorkflowDefinitions(context.Context, uuid.UUID) ([]projectci.WorkflowDefinition, error)
	WorkflowDefinition(context.Context, uuid.UUID, string) (projectci.WorkflowDefinition, error)
	CreateWorkflowDefinition(context.Context, projectci.WorkflowDefinition) error
	UpdateWorkflowDefinition(context.Context, string, int, projectci.WorkflowDefinition) error
	ListTeamWorkflows(context.Context, uuid.UUID) ([]projectci.TeamWorkflow, error)
	ListTeamRegistries(context.Context, uuid.UUID) ([]projectci.TeamRegistry, error)
	FindTeamRegistry(context.Context, uuid.UUID, string) (*projectci.TeamRegistry, error)
	FindSystemArgoConfig(context.Context) (*projectci.ServerConfig, error)
	FindProject(context.Context, uuid.UUID) (project.Project, error)
	FindProjectCIConfig(context.Context, uuid.UUID) (*projectci.Config, error)
	FilteredProjectCIRuns(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, uuid.UUID) ([]projectci.Run, error)
	FindProjectCIRun(context.Context, uuid.UUID) (projectci.Run, error)
}

func (h handlers) teamWorkflows(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if h.projectCIQueries == nil {
		writeError(c, 503, "CI_UNAVAILABLE", "工作流服务暂不可用。")
		return
	}
	rows, err := h.projectCIQueries.ListTeamWorkflows(c.Request.Context(), *scopeFrom(c).ActiveTeamID)
	if err != nil {
		writeError(c, 503, "CI_UNAVAILABLE", "读取团队工作流失败。")
		return
	}
	writeSuccess(c, 200, rows)
}

type ProjectCIAccess interface {
	RuntimeLogs(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, uuid.UUID) (string, error)
	InspectPlan(context.Context, *delivery.Plan) error
	TargetIdentity(context.Context, uuid.UUID, delivery.Setup) (delivery.Identity, error)
	EditTeamCredential(context.Context, uuid.UUID, uuid.UUID, string, string, string, string) error
	MapTeamCredential(context.Context, uuid.UUID, uuid.UUID, uuid.UUID) (string, error)
	DeliveryCatalogue(context.Context, uuid.UUID) ([]credential.DeliveryEnvironment, []credential.DeploymentTarget, error)
	DeleteTeamCredential(context.Context, uuid.UUID, uuid.UUID) error
	SystemArgoInput(context.Context) (projectci.Input, error)
	LoadProjectCIInput(context.Context, uuid.UUID) (projectci.Input, error)
	ProjectCICheckInput(context.Context, uuid.UUID, uuid.UUID) (projectci.Input, error)
}
type ProjectCICommands interface {
	VerifyArtifact(context.Context, command.Actor, string, command.VerifyArtifact) (operation.Operation, error)
	ConfigureProjectCI(context.Context, command.Actor, string, command.ConfigureProjectCI) (operation.Operation, error)
	RunProjectCI(context.Context, command.Actor, string, command.RunProjectCI) (operation.Operation, error)
	CancelProjectCI(context.Context, command.Actor, string, command.CancelProjectCI) (operation.Operation, error)
}

func ciError(c *gin.Context, err error) bool {
	if err == nil {
		return false
	}
	switch {
	case errors.Is(err, projectci.ErrPlanChanged):
		writeError(c, 409, "BUILD_PLAN_CHANGED", "构建方案已变更、停用或名称重复，请刷新后检查。")
	case errors.Is(err, projectci.ErrTemplateInvalid):
		writeError(c, 400, "CI_TEMPLATE_INVALID", projectci.TemplateErrorMessage(err))
	case errors.Is(err, projectci.ErrNotFound), errors.Is(err, gorm.ErrRecordNotFound):
		writeError(c, 404, "CI_RUN_NOT_FOUND", "项目或集成记录不存在。")
	case errors.Is(err, projectci.ErrNotConfigured):
		writeError(c, 409, "CI_NOT_CONFIGURED", "请先配置并启用项目 CI。")
	case errors.Is(err, projectci.ErrConflict):
		writeError(c, 409, "CI_STATE_CONFLICT", "集成记录状态已变更，请刷新后重试。")
	case errors.Is(err, projectci.ErrCredential), errors.Is(err, projectci.ErrRemoteDenied), errors.Is(err, credential.ErrNotFound):
		writeError(c, 409, "CI_CREDENTIAL_UNAVAILABLE", "Argo 访问凭据不可用，请检查授权及撤销状态。")
	case errors.Is(err, projectci.ErrInvalid):
		writeError(c, 409, "CI_COMMIT_NOT_SYNCED", "所选 Commit 尚未同步，请先刷新代码仓库。")
	case errors.Is(err, projectci.ErrRemoteMissing):
		writeError(c, 404, "CI_TEMPLATE_NOT_FOUND", "Argo 模板、执行实例或日志不存在。")
	case errors.Is(err, projectci.ErrRemote):
		writeError(c, 502, "ARGO_UNAVAILABLE", "无法读取 Argo 服务，请检查地址、证书和服务状态。")
	default:
		return credentialCommandError(c, err)
	}
	return true
}

func (h handlers) ciProject(c *gin.Context) (project.Project, bool) {
	c.Header("Cache-Control", "no-store")
	if scopeFrom(c).ActiveTeamID == nil {
		writeError(c, 400, "TEAM_CONTEXT_REQUIRED", "请选择当前团队。")
		return project.Project{}, false
	}
	if h.projectCIQueries == nil || h.projectCICommands == nil || h.projectCIAccess == nil {
		writeError(c, 503, "CI_UNAVAILABLE", "项目集成服务暂不可用。")
		return project.Project{}, false
	}
	id, err := commandPathID(c.Param("project_id"))
	if err != nil {
		writeError(c, 400, "INVALID_COMMAND", "项目地址无效。")
		return project.Project{}, false
	}
	p, err := h.projectCIQueries.FindProject(c.Request.Context(), id)
	if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && (p.TeamID != *scopeFrom(c).ActiveTeamID || p.Status != project.StatusActive)) {
		writeError(c, 404, "PROJECT_NOT_FOUND", "项目不存在。")
		return p, false
	}
	if err != nil {
		writeError(c, 503, "CI_UNAVAILABLE", "项目集成服务暂不可用。")
		return p, false
	}
	if p.SourceKind() != project.SourceGit && c.Request.Method != http.MethodGet {
		writeError(c, 409, "PROJECT_GIT_REQUIRED", "项目未关联 Git 仓库。")
		return p, false
	}
	return p, true
}

func (h handlers) projectCIConfig(c *gin.Context) {
	p, ok := h.ciProject(c)
	if !ok {
		return
	}
	value, err := h.projectCIQueries.FindProjectCIConfig(c.Request.Context(), p.ID)
	if ciError(c, err) {
		return
	}
	server, err := h.projectCIQueries.FindSystemArgoConfig(c.Request.Context())
	if ciError(c, err) {
		return
	}
	key := "default"
	if value != nil {
		key = value.RegistryKey
	}
	registry, err := h.projectCIQueries.FindTeamRegistry(c.Request.Context(), p.TeamID, key)
	if ciError(c, err) {
		return
	}
	registries, err := h.projectCIQueries.ListTeamRegistries(c.Request.Context(), p.TeamID)
	if ciError(c, err) {
		return
	}
	registries = slices.DeleteFunc(registries, func(r projectci.TeamRegistry) bool { return !r.IsImage() })
	if !registry.IsImage() {
		registry = nil
	}
	var fields []projectci.RunParameter
	if value != nil {
		if name, ok := projectci.TeamTemplateName(value.Template); ok {
			d, e := h.projectCIQueries.WorkflowDefinition(c.Request.Context(), p.TeamID, name)
			if e == nil {
				fields, e = d.RunParameters()
				value.DefinitionVersion = d.Version
			}
			if e != nil && !errors.Is(e, gorm.ErrRecordNotFound) && ciError(c, e) {
				return
			}
		}
	}
	namespace, err := h.projectCIQueries.CIRegistryNamespace(c.Request.Context(), p.TeamID)
	if ciError(c, err) {
		return
	}
	writeSuccess(c, 200, gin.H{"snapshots_enabled": snapshotsEnabled(p.ID), "dockerfile_enabled": projectci.BuildEnabled(p.ID), "registry_namespace": namespace, "run_parameters": fields, "registries": registries, "configuration": value, "team_registry": registry, "platform_available": server != nil && server.Enabled && server.HasToken})
}
func (h handlers) listProjectCI(c *gin.Context) {
	p, ok := h.ciProject(c)
	if !ok {
		return
	}
	var planID, batchID uuid.UUID
	for key, dest := range map[string]*uuid.UUID{"plan_id": &planID, "batch_id": &batchID} {
		if ids, present := c.GetQueryArray(key); present {
			id, err := uuid.Parse(ids[0])
			if err != nil || id == uuid.Nil || len(ids) != 1 || id.String() != ids[0] {
				writeError(c, 400, "INVALID_COMMAND", "流水线或批次标识无效。")
				return
			}
			*dest = id
		}
	}
	values, err := h.projectCIQueries.FilteredProjectCIRuns(c.Request.Context(), p.TeamID, p.ID, planID, batchID)
	if ciError(c, err) {
		return
	}
	writeSuccess(c, 200, values)
}

func (h handlers) configureProjectCI(c *gin.Context) {
	p, ok := h.ciProject(c)
	if !ok {
		return
	}
	var body struct {
		ExpectedVersion int               `json:"expected_version"`
		SecretMode      string            `json:"secret_mode"`
		RegistryKey     string            `json:"registry_key"`
		Environment     map[string]string `json:"environment_parameters"`
		Template        string            `json:"workflow_template"`
		Enabled         bool              `json:"enabled"`
	}
	if decodeCommand(c, &body) != nil {
		writeError(c, 400, "INVALID_COMMAND", "CI 配置无效。")
		return
	}
	op, err := h.projectCICommands.ConfigureProjectCI(c.Request.Context(), command.Actor{UserID: sessionFrom(c).User.ID, Scope: scopeFrom(c)}, idempotencyKeyFrom(c), command.ConfigureProjectCI{TeamID: p.TeamID, ProjectID: p.ID, ExpectedVersion: body.ExpectedVersion, Template: body.Template, Enabled: body.Enabled, RegistryKey: body.RegistryKey, SecretMode: body.SecretMode, Environment: body.Environment})
	if ciError(c, err) {
		return
	}
	writeSuccess(c, 200, operationDTO{OperationID: op.ID.String()})
}
func (h handlers) runProjectCI(c *gin.Context) {
	p, ok := h.ciProject(c)
	if !ok {
		return
	}
	var body struct {
		BuildPlan         *projectci.PlanSelection     `json:"build_plan"`
		Dockerfile        *projectci.DockerfileRequest `json:"dockerfile"`
		Branch            string                       `json:"branch"`
		Commit            string                       `json:"commit"`
		Parameters        map[string]string            `json:"parameters"`
		DefinitionVersion int                          `json:"definition_version"`
	}
	if decodeCommand(c, &body) != nil {
		writeError(c, 400, "INVALID_COMMAND", "CI 执行参数无效。")
		return
	}
	op, err := h.projectCICommands.RunProjectCI(c.Request.Context(), command.Actor{UserID: sessionFrom(c).User.ID, Scope: scopeFrom(c)}, idempotencyKeyFrom(c), command.RunProjectCI{TeamID: p.TeamID, ProjectID: p.ID, Branch: body.Branch, Commit: body.Commit, Parameters: body.Parameters, DefinitionVersion: body.DefinitionVersion, Dockerfile: body.Dockerfile, BuildPlan: body.BuildPlan})
	if ciError(c, err) {
		return
	}
	writeSuccess(c, 200, operationDTO{OperationID: op.ID.String()})
}
func (h handlers) cancelProjectCI(c *gin.Context) {
	p, ok := h.ciProject(c)
	if !ok {
		return
	}
	id, err := commandPathID(c.Param("run_id"))
	var body struct{}
	if err != nil || decodeCommand(c, &body) != nil {
		writeError(c, 400, "INVALID_COMMAND", "CI 取消参数无效。")
		return
	}
	op, err := h.projectCICommands.CancelProjectCI(c.Request.Context(), command.Actor{UserID: sessionFrom(c).User.ID, Scope: scopeFrom(c)}, idempotencyKeyFrom(c), command.CancelProjectCI{TeamID: p.TeamID, ProjectID: p.ID, RunID: id})
	if ciError(c, err) {
		return
	}
	writeSuccess(c, 200, operationDTO{OperationID: op.ID.String()})
}
func (h handlers) checkProjectCI(c *gin.Context) {
	p, ok := h.ciProject(c)
	if !ok {
		return
	}
	var body struct{}
	if decodeCommand(c, &body) != nil {
		writeError(c, 400, "INVALID_COMMAND", "检查参数无效。")
		return
	}
	in, err := h.projectCIAccess.ProjectCICheckInput(c.Request.Context(), p.TeamID, p.ID)
	defer clear(in.Token)
	if ciError(c, err) {
		return
	}
	if h.projectCIClient == nil {
		writeError(c, 503, "CI_UNAVAILABLE", "项目集成服务暂不可用。")
		return
	}
	if ciError(c, h.projectCIClient.Check(c.Request.Context(), in)) {
		return
	}
	writeSuccess(c, 200, map[string]any{"connected": true, "workflow_template": in.Run.Configuration.Template})
}
func (h handlers) listProjectCITemplates(c *gin.Context) {
	p, ok := h.ciProject(c)
	if !ok {
		return
	}
	definitions, err := h.projectCIQueries.ListWorkflowDefinitions(c.Request.Context(), p.TeamID)
	if ciError(c, err) {
		return
	}
	names := make([]string, 0, len(definitions))
	for _, definition := range definitions {
		names = append(names, "team/"+definition.Name)
	}
	writeSuccess(c, 200, names)
}

func (h handlers) previewProjectCI(c *gin.Context) {
	p, ok := h.ciProject(c)
	if !ok {
		return
	}
	var body struct {
		Template    string            `json:"workflow_template"`
		SecretMode  string            `json:"secret_mode"`
		RegistryKey string            `json:"registry_key"`
		Environment map[string]string `json:"environment_parameters"`
	}

	if decodeCommand(c, &body) != nil || !projectci.ValidCIReference(body.Template) {
		writeError(c, 400, "INVALID_COMMAND", "请选择当前团队的工作流。")
		return
	}
	ctx := c.Request.Context()
	in, err := h.projectCIAccess.SystemArgoInput(ctx)
	defer clear(in.Token)
	if ciError(c, err) {
		return
	}
	if !in.Run.Configuration.Enabled {
		writeError(c, 409, "ARGO_DISABLED", "平台 Argo 尚未启用。")
		return
	}
	in.Run.TeamID, in.Run.ProjectID, in.Run.RepositoryURL = p.TeamID, p.ID, p.RepositoryURL
	in.Run.Branch = p.DefaultBranch
	in.Run.Configuration.Template = body.Template
	if name, local := projectci.TeamTemplateName(body.Template); local {
		d, e := h.projectCIQueries.WorkflowDefinition(ctx, p.TeamID, name)
		if ciError(c, e) {
			return
		}
		if ciError(c, d.Bind(&in.Run.Configuration, nil, false)) {
			return
		}
	}
	if !projectci.ValidProjectEnvironment(body.Environment) {
		writeError(c, 400, "INVALID_COMMAND", "环境参数无效。")
		return
	}
	in.Run.Configuration.Environment = body.Environment
	if ciError(c, projectci.ValidateSecretRefs(ctx, h.projectCIQueries, p.TeamID, body.Environment, body.SecretMode)) {
		return
	}
	registry, err := h.projectCIQueries.FindTeamRegistry(ctx, p.TeamID, body.RegistryKey)
	if ciError(c, err) {
		return
	}
	if registry != nil && !registry.IsImage() {
		writeError(c, 400, "INVALID_REGISTRY", "请选择镜像仓库。")
		return
	}
	namespace, err := h.projectCIQueries.CIRegistryNamespace(ctx, p.TeamID)
	if ciError(c, err) {
		return
	}
	projectci.ApplyTeamRegistry(&in.Run.Configuration, registry, namespace)
	if h.projectCIClient == nil {
		writeError(c, 503, "CI_UNAVAILABLE", "项目集成服务暂不可用。")
		return
	}
	manifest, warning, err := h.projectCIClient.Preview(ctx, in)
	if ciError(c, err) {
		return
	}
	if c.Query("view") == "summary" {
		summary, err := manifest.Summary()
		if ciError(c, err) {
			return
		}
		writeSuccess(c, 200, gin.H{"summary": summary, "validation_error": warning})
		return
	}
	content, err := manifest.YAML()
	if ciError(c, err) {
		return
	}
	writeSuccess(c, 200, gin.H{"yaml": content, "validation_error": warning})
}

func (h handlers) scopedCIRun(c *gin.Context) (projectci.Run, bool) {
	p, ok := h.ciProject(c)
	if !ok {
		return projectci.Run{}, false
	}
	id, err := commandPathID(c.Param("run_id"))
	if err != nil {
		writeError(c, 400, "INVALID_COMMAND", "CI 记录地址无效。")
		return projectci.Run{}, false
	}
	run, err := h.projectCIQueries.FindProjectCIRun(c.Request.Context(), id)
	if ciError(c, err) {
		return projectci.Run{}, false
	}
	if run.ProjectID != p.ID || run.TeamID != p.TeamID {
		writeError(c, 404, "CI_RUN_NOT_FOUND", "集成记录不存在。")
		return projectci.Run{}, false
	}
	return run, true
}

func (h handlers) getProjectCI(c *gin.Context) {
	if run, ok := h.scopedCIRun(c); ok {
		writeSuccess(c, 200, run)
	}
}

func (h handlers) projectCILogs(c *gin.Context) {
	run, ok := h.scopedCIRun(c)
	if !ok {
		return
	}
	if h.ciLogReader == nil {
		writeError(c, 503, "CI_UNAVAILABLE", "项目集成日志暂不可用。")
		return
	}
	var opts projectci.LogOptions
	q := c.Request.URL.Query()
	for k, values := range q {
		if run.Configuration.Dockerfile == nil || (k != "step" && k != "tail") || len(values) != 1 {
			writeError(c, 400, "INVALID_LOG_OPTIONS", "不支持此日志查询条件。")
			return
		}
	}
	opts.Step = q.Get("step")
	if q.Has("tail") {
		opts.Tail, _ = strconv.Atoi(q.Get("tail"))
	}
	if !opts.Valid() || (q.Has("tail") && opts.Tail == 0) {
		writeError(c, 400, "INVALID_LOG_OPTIONS", "请选择构建或推送步骤和有效的日志行数。")
		return
	}
	in, err := h.projectCIAccess.LoadProjectCIInput(c.Request.Context(), run.ID)
	defer clear(in.Token)
	if ciError(c, err) {
		return
	}
	in.LogOptions = opts
	text, err := h.ciLogReader.Logs(c.Request.Context(), in)
	if ciError(c, err) {
		return
	}
	writeSuccess(c, 200, gin.H{"content": text, "status": in.Run.Status, "steps": in.Run.Steps})
}
