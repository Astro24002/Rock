package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"rock/internal/controlplane/resources"
	"rock/internal/controlplane/scope"
)

type ResourceReader interface {
	Namespaces(uuid.UUID) ([]string, error)
	IngressClasses(context.Context, uuid.UUID, string) ([]string, error)
	ManifestYAML(context.Context, uuid.UUID, string, string, string, uuid.UUID) (string, error)
	List(context.Context, uuid.UUID, string, string) ([]resources.Workload, error)
	ListInfrastructure(context.Context, uuid.UUID, string, string) ([]resources.Infrastructure, error)
	ListEvents(context.Context, uuid.UUID, string) ([]resources.Event, error)
	Diagnose(context.Context, uuid.UUID, string, string, string, uuid.UUID, string, resources.LogOptions) (resources.Diagnostic, error)
	Topology(context.Context, uuid.UUID, string, string, string, uuid.UUID) (resources.Topology, error)
	Panorama(context.Context, uuid.UUID, string, resources.ConfigurationAccess) (resources.Panorama, error)
	Configuration(context.Context, uuid.UUID, string, string, string, uuid.UUID) (resources.Configuration, error)
	SecretField(context.Context, uuid.UUID, string, string, uuid.UUID, string, string) (resources.SecretValue, error)
}

type ResourceStore interface {
	BeginResourceLog(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, uuid.UUID, string, string) (uuid.UUID, error)
	FinishResourceLog(context.Context, uuid.UUID, bool) error
	LinkResourceApplications(context.Context, uuid.UUID, string, *resources.Topology) error
}

type ResourceCreator interface {
	Submit(context.Context, uuid.UUID, uuid.UUID, uuid.UUID, string, resources.CreationRequest, func() error) (resources.CreationResult, error)
}

type ResourceEditor interface {
	Edit(context.Context, resources.EditTarget, *resources.EditRequest, func() error) (resources.EditResult, error)
}

func editResource(d Dependencies, dry bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		s := scopeFrom(c)
		if s.ActiveTeamID == nil || s.MembershipID == nil || s.MembershipRole == nil || !s.MembershipRole.CanDevelop() {
			writeError(c, 403, "TEAM_ACCESS_DENIED", "需要团队管理员或开发人员权限")
			return
		}
		uid, err := uuid.Parse(c.Param("uid"))
		if err != nil || uid.String() != c.Param("uid") || c.Request.URL.RawQuery != "" {
			writeError(c, 400, "INVALID_RESOURCE_EDIT", "资源标识无效")
			return
		}
		var input *resources.EditRequest
		if c.Request.Method == http.MethodPost {
			c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10)
			input = &resources.EditRequest{}
			if decodeCommand(c, input) != nil || input.Version == "" || (len(input.Changes) == 0 && (input.Section == "" || len(input.Values) == 0)) || (input.PlanID == nil) != dry || !dry && *input.PlanID == uuid.Nil {
				writeError(c, 400, "INVALID_RESOURCE_EDIT", "请检查变更字段和预检查凭证")
				return
			}
		}
		target := resources.EditTarget{Team: *s.ActiveTeamID, Actor: s.ActorUserID, Member: *s.MembershipID, Namespace: c.Param("namespace"), Collection: c.Param("kind"), Name: c.Param("name"), UID: uid}
		out, err := d.ResourceEditor.Edit(c.Request.Context(), target, input, func() error { return recheckResourceScope(c, d, s) })
		switch err {
		case nil:
			writeSuccess(c, 200, out)
		case errResourceLogin:
			writeError(c, 401, "AUTHENTICATION_REQUIRED", "登录已失效")
		case errResourceRole, resources.ErrDenied, resources.ErrCreationProtected:
			writeError(c, 403, "EDIT_DENIED", "当前团队权限或环境保护策略不允许直接修改资源。")
		case resources.ErrRBAC:
			writeError(c, 403, "EDIT_RBAC", "集群拒绝操作，请核对服务账号权限及准入策略。")
		case resources.ErrUnconfirmed:
			writeError(c, 409, "EDIT_CONFIRM_OVERWRITE", "请重新预检并确认其他管理方可能覆盖本次修改。")
		case resources.ErrUnsafeImage:
			writeError(c, 403, "EDIT_IMAGE", "Pod 未显式禁用服务账号令牌挂载，仅允许更换同一镜像仓库的 IMAGE_TAG。")
		case resources.ErrImageIdentity:
			writeError(c, 403, "EDIT_IMAGE", "Pod 指定了自定义服务账号或显式启用令牌挂载，请通过受控发布流程更换镜像。")
		case resources.ErrImageMount:
			writeError(c, 403, "EDIT_IMAGE", "Pod 引用了 Secret 或使用了非 ConfigMap、emptyDir 的卷，请通过受控发布流程更换镜像。")
		case resources.ErrImagePrivileges:
			writeError(c, 403, "EDIT_IMAGE", "Pod 使用宿主命名空间或额外容器权限，请通过受控发布流程更换镜像。")
		case resources.ErrImageConfirmation:
			writeError(c, 409, "EDIT_CONFIRM_IMAGE", "请重新预检并确认新镜像可能继承服务账号权限。")
		case resources.ErrPlan, resources.ErrChanged:
			writeError(c, 409, "EDIT_CHANGED", "资源已变化或预检查已失效，请重新读取后再操作。")
		case resources.ErrBackend:
			writeError(c, 400, "EDIT_BACKEND", "请选择同一命名空间中存在的 Service 及其 TCP 端口。")
		case resources.ErrNoChange:
			writeError(c, 400, "EDIT_UNCHANGED", "实际配置没有变化。")
		case resources.ErrKind:
			writeError(c, 400, "EDIT_INVALID", "不支持该变更或集群校验未通过，请核对字段格式及取值。")
		default:
			writeError(c, 503, "EDIT_UNAVAILABLE", "无法确认操作结果，请刷新资源核对。")
		}
	}
}

func createResources(d Dependencies, dry bool) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		s := scopeFrom(c)
		if s.MembershipID == nil || s.ActiveTeamID == nil {
			writeError(c, 403, "TEAM_ACCESS_DENIED", "团队身份无效")
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 512<<10)
		var input resources.CreationRequest
		if c.Request.URL.RawQuery != "" || decodeCommand(c, &input) != nil || (input.PlanID == nil) != dry || (!dry && *input.PlanID == uuid.Nil) {
			writeError(c, 400, "INVALID_MANIFEST", "请检查资源清单、大小和预检查凭证")
			return
		}
		out, err := d.ResourceCreator.Submit(c.Request.Context(), *s.ActiveTeamID, s.ActorUserID, *s.MembershipID, c.Param("namespace"), input, func() error { return recheckResourceScope(c, d, s) })
		switch {
		case err == nil:
			writeSuccess(c, 200, out)
		case errors.Is(err, resources.ErrKind):
			writeError(c, 400, "INVALID_MANIFEST", "请在指定命名空间提交 1 至 10 个资源")
		case errors.Is(err, resources.ErrCreationProtected):
			writeError(c, 403, "RESOURCE_CREATE_PROTECTED", "该命名空间绑定的环境不允许直接创建资源。请选择允许直接创建的开发、测试或预发环境。")
		case errors.Is(err, resources.ErrDenied):
			writeError(c, 403, "RESOURCE_CREATE_DENIED", "当前团队无权在此命名空间创建资源。请刷新授权范围，选择已分配的业务命名空间。")
		case errors.Is(err, resources.ErrPlan):
			writeError(c, 409, "RESOURCE_PLAN_CHANGED", "预检查已过期、已使用或内容发生变化，请核对资源并重新预检查。")
		default:
			writeError(c, 503, "RESOURCE_SUBMISSION_UNAVAILABLE", "操作结果未确认，请刷新资源列表核对后重试。")
		}
	}
}

var (
	resourceLabel    = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)
	errResourceLogin = errors.New("resource session expired")
	errResourceRole  = errors.New("resource role denied")
	errResourceAudit = errors.New("resource audit unavailable")
)

func historyPolicy(store resources.HistoryStore) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		ctx := c.Request.Context()
		var p resources.HistoryPolicy
		var err error
		if c.Request.Method == http.MethodPut {
			if decodeCommand(c, &p) != nil || !p.Valid() {
				writeError(c, 400, "INVALID_HISTORY_POLICY", "版本数须为 1–50，保留天数须为 1–365，删除后期限不得超过总期限")
				return
			}
			err = store.SetHistoryPolicy(ctx, sessionFrom(c).User.ID, p)
		} else {
			p, err = store.HistoryPolicy(ctx)
		}
		if errors.Is(err, resources.ErrDenied) {
			writeError(c, 403, "ADMIN_REQUIRED", "需要平台管理员权限")
			return
		}
		if err != nil {
			writeError(c, 503, "HISTORY_UNAVAILABLE", "历史保留设置暂不可用")
			return
		}
		writeSuccess(c, 200, p)
	}
}

func resourceHandler(d Dependencies) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Cache-Control", "no-store")
		if d.ResourceEditor != nil && c.Param("action") == "edit" && c.Param("container") == "" {
			editResource(d, true)(c)
			return
		}
		if c.Request.URL.RawQuery != "" && c.Param("action") != "logs" && c.Param("action") != "history" {
			writeError(c, 400, "INVALID_RESOURCE_QUERY", "不支持的资源查询参数")
			return
		}
		s := scopeFrom(c)
		if s.ActiveTeamID == nil || s.MembershipID == nil || s.MembershipRole == nil || !s.MembershipRole.Valid() {
			writeError(c, 403, "TEAM_ACCESS_DENIED", "无权访问该团队")
			return
		}
		data, err := readResource(c, d, s)
		if c.Writer.Written() {
			// An SSE response cannot change HTTP status after its first frame.
			if err != nil && !errors.Is(err, context.DeadlineExceeded) && c.Request.Context().Err() == nil {
				status := 503
				switch {
				case errors.Is(err, errResourceLogin):
					status = 401
				case errors.Is(err, errResourceRole), errors.Is(err, resources.ErrDenied), errors.Is(err, resources.ErrRBAC):
					status = 403
				case errors.Is(err, resources.ErrChanged):
					status = 409
				}
				_ = writeLogFrame(c, gin.H{"error": status})
			}
			return
		}
		if err != nil {
			switch {
			case errors.Is(err, errResourceLogin):
				writeError(c, 401, "AUTHENTICATION_REQUIRED", "登录已失效")
			case errors.Is(err, errResourceRole):
				writeError(c, 403, "TEAM_ACCESS_DENIED", "当前团队权限不足或已变更")
			case errors.Is(err, errResourceAudit):
				writeError(c, 503, "RESOURCE_AUDIT_UNAVAILABLE", "日志审计不可用，未返回日志")
			case errors.Is(err, resources.ErrLogRBAC):
				writeError(c, 403, "RESOURCE_READER_DENIED", "Kubernetes 拒绝读取 Pod 日志，请联系集群管理员检查 Rock 服务账号在当前命名空间的 get pods/log 权限。")
			case errors.Is(err, resources.ErrPreviousLog):
				writeError(c, 404, "PREVIOUS_LOG_UNAVAILABLE", "上一次实例的日志不可用，容器可能尚未重启或日志已被清理。")
			case errors.Is(err, resources.ErrLogPending):
				writeError(c, 503, "CONTAINER_LOG_PENDING", "当前容器日志尚不可用，请检查容器启动状态和事件。")
			case errors.Is(err, resources.ErrMetricsUnavailable):
				writeError(c, 503, "RESOURCE_METRICS_UNAVAILABLE", "暂时无法获取该实例的指标")
			case errors.Is(err, resources.ErrKind):
				writeError(c, 400, "INVALID_RESOURCE_KIND", "不支持的资源类型")
			case errors.Is(err, resources.ErrDenied):
				writeError(c, 403, "RESOURCE_ACCESS_DENIED", "当前团队无权访问此命名空间")
			case errors.Is(err, resources.ErrRBAC):
				writeError(c, 403, "RESOURCE_READER_DENIED", "集群未授予服务账号所需的读取权限")
			case errors.Is(err, resources.ErrChanged):
				writeError(c, 409, "RESOURCE_CHANGED", "命名空间或资源已变更，请刷新后重试")
			case errors.Is(err, resources.ErrLimit):
				writeError(c, 413, "RESOURCE_LIMIT", "资源列表超出读取上限，未返回部分数据")
			default:
				writeError(c, 503, "RESOURCE_UNAVAILABLE", "集群连接或资源授权配置不可用")
			}
			return
		}
		writeSuccess(c, 200, data)
	}
}

func writeLogFrame(c *gin.Context, data any) error {
	b, err := json.Marshal(data)
	if err != nil {
		return err
	}
	if !c.Writer.Written() {
		c.Header("Content-Type", "text/event-stream")
		c.Header("X-Accel-Buffering", "no")
	}
	controller := http.NewResponseController(c.Writer)
	_ = controller.SetWriteDeadline(time.Now().Add(20 * time.Second))
	if _, err := c.Writer.Write(append(append([]byte("data: "), b...), '\n', '\n')); err != nil {
		return err
	}
	return controller.Flush()
}

func readResource(c *gin.Context, d Dependencies, s scope.RequestScope) (data any, err error) {
	ctx, team := c.Request.Context(), *s.ActiveTeamID
	ns, kind, action, container := c.Param("namespace"), c.Param("kind"), c.Param("action"), c.Param("container")
	access := resources.ConfigurationAccess{ConfigMaps: s.MembershipRole.CanDeliver(), Secrets: s.MembershipRole.CanDevelop()}
	canRead := func(kind string) bool {
		switch kind {
		case "configmaps":
			return access.ConfigMaps
		case "secrets":
			return access.Secrets
		default:
			return true
		}
	}
	if !canRead(kind) {
		return nil, errResourceRole
	}
	var uid uuid.UUID
	if action != "" {
		if kind == "events" {
			return nil, resources.ErrKind
		}
		uid, err = uuid.Parse(c.Param("uid"))
		if err != nil || uid == uuid.Nil || uid.String() != c.Param("uid") || !resourceLabel.MatchString(ns) || (action == "logs") != (container != "") {
			return nil, resources.ErrKind
		}
	}
	if action == "logs" {
		if kind != "pods" || !resourceLabel.MatchString(container) {
			return nil, resources.ErrKind
		}
		opts, parseErr := resources.ParseLogOptions(container, c.Request.URL.RawQuery)
		if parseErr != nil {
			return nil, parseErr
		}
		if d.ResourceStore == nil {
			return nil, errResourceAudit
		}
		id, auditErr := d.ResourceStore.BeginResourceLog(ctx, team, s.ActorUserID, *s.MembershipID, uid, ns, container)
		if auditErr != nil {
			return nil, errResourceAudit
		}
		// Keep an interrupted read auditable, and never release data on audit failure.
		finished := false
		finishAudit := func(allowed bool) error {
			finished = true
			finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
			defer cancel()
			if d.ResourceStore.FinishResourceLog(finish, id, allowed) != nil {
				return errResourceAudit
			}
			return nil
		}
		defer func() {
			if !finished && finishAudit(false) != nil {
				data, err = nil, errResourceAudit
			}
		}()
		if c.GetHeader("Accept") == "text/event-stream" {
			opts.Stream = func(batch *resources.DiagnosticLog) error {
				if err := recheckResourceScope(c, d, s); err != nil {
					return err
				}
				if !finished {
					if err := finishAudit(true); err != nil {
						return err
					}
				}
				return writeLogFrame(c, batch)
			}
			_, err = d.Resources.Diagnose(ctx, team, ns, kind, c.Param("name"), uid, action, opts)
			return nil, err
		}
		data, err = d.Resources.Diagnose(ctx, team, ns, kind, c.Param("name"), uid, action, opts)
		if err == nil {
			err = recheckResourceScope(c, d, s)
		}
		if err == nil {
			err = finishAudit(true)
		}
		return data, err
	}
	switch action {
	case "history":
		if d.ResourceHistory == nil {
			return nil, resources.ErrUnavailable
		}
		var version uint64
		if query := c.Request.URL.RawQuery; query != "" {
			version, err = strconv.ParseUint(c.Query("version"), 10, 64)
			if err != nil || version == 0 || query != "version="+strconv.FormatUint(version, 10) {
				return nil, resources.ErrKind
			}
		}
		data, err = d.ResourceHistory.Read(ctx, team, ns, kind, c.Param("name"), uid, version)
	case "yaml":
		var manifest string
		manifest, err = d.Resources.ManifestYAML(ctx, team, ns, kind, c.Param("name"), uid)
		data = gin.H{"yaml": manifest}
	case "details", "events", "metrics":
		if action == "details" && (kind == "configmaps" || kind == "secrets") {
			data, err = d.Resources.Configuration(ctx, team, ns, kind, c.Param("name"), uid)
		} else {
			data, err = d.Resources.Diagnose(ctx, team, ns, kind, c.Param("name"), uid, action, resources.LogOptions{})
		}
	case "topology":
		if d.ResourceStore == nil {
			return nil, resources.ErrUnavailable
		}
		var graph resources.Topology
		graph, err = d.Resources.Topology(ctx, team, ns, kind, c.Param("name"), uid)
		if err == nil {
			err = d.ResourceStore.LinkResourceApplications(ctx, team, ns, &graph)
		}
		data = graph
	case "":
		if kind == "" {
			data, err = d.Resources.Namespaces(team)
		} else if kind == "panorama" {
			data, err = d.Resources.Panorama(ctx, team, ns, access)
		} else {
			var items any
			switch {
			case kind == "ingressclasses":
				if !s.MembershipRole.CanDevelop() {
					return nil, errResourceRole
				}
				items, err = d.Resources.IngressClasses(ctx, team, ns)
			case kind == "events":
				var events []resources.Event
				events, err = d.Resources.ListEvents(ctx, team, ns)
				items = slices.DeleteFunc(events, func(e resources.Event) bool { return !canRead(e.Object.Kind) })
			case resources.IsInfrastructure(kind):
				items, err = d.Resources.ListInfrastructure(ctx, team, ns, kind)
			default:
				items, err = d.Resources.List(ctx, team, ns, kind)
			}
			data = gin.H{"items": items, "observed_at": time.Now().UTC()}
		}
	default:
		return nil, resources.ErrKind
	}
	if err == nil {
		err = recheckResourceScope(c, d, s)
	}
	return data, err
}

// A paginated Kubernetes read can outlive a logout or membership change.
func recheckResourceScope(c *gin.Context, d Dependencies, s scope.RequestScope) error {
	ctx := c.Request.Context()
	if d.Accounts != nil {
		raw, _ := c.Cookie(browserCookie)
		principal, err := d.Accounts.Authenticate(ctx, raw)
		if err != nil || principal.Subject != s.ActorUserID {
			return errResourceLogin
		}
	}
	current, err := d.Scope.ResolveTeam(ctx, scope.TeamRequest{ActorUserID: s.ActorUserID, HeaderTeamID: s.ActiveTeamID.String(), PathTeamID: c.Param("team_id"), AuthenticatedAt: s.AuthenticatedAt})
	if err != nil || current.MembershipID == nil || *current.MembershipID != *s.MembershipID || current.MembershipRole == nil || *current.MembershipRole != *s.MembershipRole {
		return errResourceRole
	}
	return nil
}
