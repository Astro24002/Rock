package projectci

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/distribution/reference"
	"gopkg.in/yaml.v3"
	"rock/internal/controlplane/project"
)

type ArgoClient struct{ client *http.Client }

func NewArgoClient(transport http.RoundTripper) *ArgoClient {
	if transport == nil {
		transport = http.DefaultTransport.(*http.Transport).Clone()
	}
	return &ArgoClient{client: &http.Client{Transport: transport, Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

type argoMetadata struct {
	Name            string            `json:"name"`
	Namespace       string            `json:"namespace"`
	UID             string            `json:"uid,omitempty"`
	ResourceVersion string            `json:"resourceVersion,omitempty"`
	Labels          map[string]string `json:"labels"`
	Annotations     map[string]string `json:"annotations,omitempty"`
}
type argoParameter struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}
type argoNode struct {
	Inputs      json.RawMessage `json:"inputs"`
	Outputs     json.RawMessage `json:"outputs"`
	ID          string          `json:"id"`
	DisplayName string          `json:"displayName"`
	Type        string          `json:"type"`
	Phase       string          `json:"phase"`
	StartedAt   *time.Time      `json:"startedAt"`
	FinishedAt  *time.Time      `json:"finishedAt"`
}
type argoWorkflow struct {
	APIVersion string                     `json:"apiVersion"`
	Kind       string                     `json:"kind"`
	Metadata   argoMetadata               `json:"metadata"`
	Spec       map[string]json.RawMessage `json:"spec"`
	Status     struct {
		Phase      string              `json:"phase"`
		StartedAt  *time.Time          `json:"startedAt"`
		FinishedAt *time.Time          `json:"finishedAt"`
		Nodes      map[string]argoNode `json:"nodes"`
		Outputs    struct {
			Parameters []argoParameter `json:"parameters"`
		} `json:"outputs"`
	} `json:"status,omitempty"`
}

func (a *ArgoClient) request(ctx context.Context, in Input, method, path string, body any, limit int64) ([]byte, error) {
	var content io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return nil, ErrInvalid
		}
		content = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, in.Run.Configuration.ServerURL+"/api/v1/"+path, content)
	if err != nil {
		return nil, ErrInvalid
	}
	token := strings.TrimPrefix(string(in.Token), "Bearer ")
	if token == "" || strings.ContainsAny(token, "\r\n") {
		return nil, ErrCredential
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if method != http.MethodGet && in.CanDispatch != nil && !in.CanDispatch(ctx) {
		return nil, ErrNoWork
	}
	response, err := a.client.Do(req)
	if err != nil {
		return nil, ErrRemote
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case 400, 422:
		return nil, ErrTemplateInvalid
	case 401, 403:
		return nil, ErrRemoteDenied
	case 404:
		return nil, ErrRemoteMissing
	case 409:
		return nil, ErrConflict
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return nil, ErrRemote
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil || int64(len(data)) > limit {
		return nil, ErrRemote
	}
	return data, nil
}

func workflowPath(r Run) string {
	return "workflows/" + url.PathEscape(r.Configuration.Namespace) + "/" + url.PathEscape(r.WorkflowName)
}

func (a *ArgoClient) template(ctx context.Context, in Input) (argoWorkflow, error) {
	var template argoWorkflow
	if _, local := TeamTemplateName(in.Run.Configuration.Template); local {
		var err error
		template, err = localTemplate(in.Run.Configuration)
		if err != nil {
			return template, err
		}
	} else {
		data, err := a.request(ctx, in, http.MethodGet, "workflow-templates/"+url.PathEscape(in.Run.Configuration.Namespace)+"/"+url.PathEscape(in.Run.Configuration.Template), nil, 4*1024*1024)
		if err != nil {
			return template, err
		}
		if json.Unmarshal(data, &template) != nil || template.Metadata.Name != in.Run.Configuration.Template || len(template.Spec) == 0 {
			return template, ErrRemote
		}
	}
	if err := applyEnvironment(template.Spec, in.Run); err != nil {
		return template, err
	}
	if err := validateTemplateCredentials(template.Spec); err != nil {
		return template, err
	}
	if err := validateTemplate(template); err != nil {
		return template, err
	}
	return template, nil
}

// Report actionable local validation failures without persisting provider responses or secrets.
func validateTemplate(template argoWorkflow) error {
	var entrypoint string
	if raw := template.Spec["entrypoint"]; len(raw) > 0 && json.Unmarshal(raw, &entrypoint) != nil {
		return ErrTemplateInvalid
	}
	if entrypoint == "" {
		if len(template.Spec["workflowTemplateRef"]) > 0 {
			return nil
		}
		return &TemplateError{Message: "WorkflowTemplate 缺少 spec.entrypoint，请在 Argo 模板中配置执行入口。"}
	}
	type parameter struct {
		Name      string          `json:"name"`
		Value     json.RawMessage `json:"value"`
		Default   json.RawMessage `json:"default"`
		ValueFrom json.RawMessage `json:"valueFrom"`
	}
	var arguments struct {
		Parameters []parameter `json:"parameters"`
	}
	if raw := template.Spec["arguments"]; len(raw) > 0 && json.Unmarshal(raw, &arguments) != nil {
		return ErrTemplateInvalid
	}
	provided := map[string]bool{"repository": true, "commit": true, "branch": true, "run_id": true}
	missing := map[string]bool{}
	for _, p := range arguments.Parameters {
		if len(p.Value) > 0 || len(p.Default) > 0 || len(p.ValueFrom) > 0 {
			provided[p.Name] = true
		} else if !provided[p.Name] {
			missing[p.Name] = true
		}
	}
	var templates []struct {
		Name   string `json:"name"`
		Inputs struct {
			Parameters []parameter `json:"parameters"`
		} `json:"inputs"`
	}
	if json.Unmarshal(template.Spec["templates"], &templates) != nil {
		return ErrTemplateInvalid
	}
	found := false
	for _, t := range templates {
		if t.Name != entrypoint {
			continue
		}
		found = true
		for _, p := range t.Inputs.Parameters {
			if !provided[p.Name] && len(p.Value) == 0 && len(p.Default) == 0 && len(p.ValueFrom) == 0 {
				missing[p.Name] = true
			}
		}
	}
	if !found && len(template.Spec["workflowTemplateRef"]) == 0 {
		return &TemplateError{Message: "spec.entrypoint 未指向模板内的有效执行入口。"}
	}
	if len(missing) > 0 {
		names := []string{}
		for name := range missing {
			if len(name) == 0 || len(name) > 128 || strings.IndexFunc(name, func(r rune) bool {
				return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '.' || r == '-')
			}) >= 0 {
				continue
			}
			names = append(names, name)
		}
		sort.Strings(names)
		if len(names) > 20 {
			names = names[:20]
		}
		message := "WorkflowTemplate 缺少必填参数值，请在 Argo 模板中补充 arguments 或默认值。"
		if len(names) > 0 {
			message += " 参数：" + strings.Join(names, ", ")
		}
		return &TemplateError{Message: message}
	}
	return nil
}

func applyEnvironment(spec map[string]json.RawMessage, run Run) error {
	values := make(map[string]string, len(run.Configuration.Environment)+4)
	for name, value := range run.Configuration.Environment {
		if (name == GitSecretParam || name == RegistrySecretParam) && value == "" {
			continue
		}
		values[name] = value
	}
	if len(values) == 0 {
		return nil
	}
	if !ValidEnvironment(values) {
		return ErrTemplateInvalid
	}
	for name, value := range run.Configuration.Parameters {
		values[name] = value
	}
	if values["build-script-relative-path"] != "" {
		values["git-repo-url"] = run.RepositoryURL
		values["git-revision"] = run.Branch
		if run.Commit != "" {
			values["git-revision"] = run.Commit
		}
		if _, configured := values["extra-env-configmap-name"]; !configured {
			values["extra-env-configmap-name"] = ""
		}
	}
	arguments := map[string]json.RawMessage{}
	if raw := spec["arguments"]; len(raw) > 0 {
		if json.Unmarshal(raw, &arguments) != nil || arguments == nil {
			return ErrTemplateInvalid
		}
	}
	var params []json.RawMessage
	if raw := arguments["parameters"]; len(raw) > 0 && json.Unmarshal(raw, &params) != nil {
		return ErrTemplateInvalid
	}
	merged := make([]json.RawMessage, 0, len(params)+len(values))
	for _, p := range params {
		var named struct {
			Name      string          `json:"name"`
			Value     json.RawMessage `json:"value"`
			Default   json.RawMessage `json:"default"`
			ValueFrom json.RawMessage `json:"valueFrom"`
		}
		if json.Unmarshal(p, &named) != nil {
			return ErrTemplateInvalid
		}
		if _, overridden := values[named.Name]; !overridden {
			if (named.Name == GitSecretParam || named.Name == RegistrySecretParam) && len(named.Value)+len(named.Default)+len(named.ValueFrom) == 0 {
				values[named.Name] = ""
				continue
			}
			merged = append(merged, p)
		}
	}
	keys := make([]string, 0, len(values))
	for name := range values {
		keys = append(keys, name)
	}
	sort.Strings(keys)
	for _, name := range keys {
		value := values[name]
		if name == "git-revision" && value == "<commit-sha>" {
			value = run.Commit
			if value == "" {
				value = "<commit-sha>"
			}
		}
		p, _ := json.Marshal(argoParameter{Name: name, Value: value})
		merged = append(merged, p)
	}
	arguments["parameters"], _ = json.Marshal(merged)
	spec["arguments"], _ = json.Marshal(arguments)
	return nil
}

func (a *ArgoClient) Check(ctx context.Context, in Input) error {
	_, err := a.template(ctx, in)
	return err
}

func (a *ArgoClient) CheckServer(ctx context.Context, in Input) error {
	data, err := a.request(ctx, in, http.MethodGet, "workflow-templates/"+url.PathEscape(in.Run.Configuration.Namespace)+"?listOptions.limit=1", nil, 4*1024*1024)
	if err != nil {
		return err
	}
	var list struct {
		Items    json.RawMessage `json:"items"`
		Metadata json.RawMessage `json:"metadata"`
	}
	if json.Unmarshal(data, &list) != nil || (len(list.Items) == 0 && len(list.Metadata) == 0) {
		return ErrRemote
	}
	return nil
}

func (a *ArgoClient) ListTemplates(ctx context.Context, in Input) ([]string, error) {
	names := []string{}
	query := url.Values{"listOptions.limit": {"100"}, "fields": {"items.metadata.name,metadata.continue"}}
	seen := map[string]bool{}
	for {
		path := "workflow-templates/" + url.PathEscape(in.Run.Configuration.Namespace) + "?" + query.Encode()
		data, err := a.request(ctx, in, http.MethodGet, path, nil, 8*1024*1024)
		if err != nil {
			return nil, err
		}
		var page struct {
			Metadata struct {
				Continue string `json:"continue"`
			} `json:"metadata"`
			Items []struct {
				Metadata argoMetadata `json:"metadata"`
			} `json:"items"`
		}
		if json.Unmarshal(data, &page) != nil {
			return nil, ErrRemote
		}
		for _, item := range page.Items {
			if ValidTemplate(item.Metadata.Name) {
				names = append(names, item.Metadata.Name)
			}
		}
		token := page.Metadata.Continue
		if token == "" {
			break
		}
		if seen[token] {
			return nil, ErrRemote
		}
		seen[token] = true
		query.Set("listOptions.continue", token)
	}
	sort.Strings(names)
	return names, nil
}

func (a *ArgoClient) Observe(ctx context.Context, in Input) (Result, error) {
	data, err := a.request(ctx, in, http.MethodGet, workflowPath(in.Run), nil, 8*1024*1024)
	if err != nil {
		return Result{}, err
	}
	return decodeWorkflow(data, in.Run)
}

func (a *ArgoClient) Ensure(ctx context.Context, in Input) (Result, error) {
	result, err := a.Observe(ctx, in)
	if err == nil {
		return result, nil
	}
	if !errors.Is(err, ErrRemoteMissing) {
		return Result{}, err
	}
	if in.Run.WorkflowUID != "" {
		return Result{}, ErrRemoteMissing
	}
	template, err := a.template(ctx, in)
	if err != nil {
		return Result{}, err
	}
	workflow, err := buildManifest(in.Run, template, in.Run.ID.String())
	if err != nil {
		return Result{}, err
	}
	data, err := a.request(ctx, in, http.MethodPost, "workflows/"+url.PathEscape(in.Run.Configuration.Namespace), map[string]any{"workflow": workflow}, 8*1024*1024)
	if errors.Is(err, ErrConflict) {
		return a.Observe(ctx, in)
	}
	if err != nil {
		return Result{}, err
	}
	return decodeWorkflow(data, in.Run)
}

type workflowManifest struct {
	APIVersion string                     `json:"apiVersion"`
	Kind       string                     `json:"kind"`
	Metadata   argoMetadata               `json:"metadata"`
	Spec       map[string]json.RawMessage `json:"spec"`
}

func buildManifest(run Run, template argoWorkflow, runID string) (workflowManifest, error) {
	// Copy the template spec so a later template edit cannot change this CI run.
	arguments := map[string]json.RawMessage{}
	if raw := template.Spec["arguments"]; len(raw) > 0 && json.Unmarshal(raw, &arguments) != nil {
		return workflowManifest{}, ErrRemote
	}
	if arguments == nil {
		arguments = map[string]json.RawMessage{}
	}
	var defaults []json.RawMessage
	if raw := arguments["parameters"]; len(raw) > 0 && json.Unmarshal(raw, &defaults) != nil {
		return workflowManifest{}, ErrRemote
	}
	reserved := map[string]string{"repository": run.RepositoryURL, "commit": run.Commit, "branch": run.Branch, "run_id": runID}
	parameters := make([]json.RawMessage, 0, len(defaults)+4)
	for _, raw := range defaults {
		var p struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(raw, &p) != nil {
			return workflowManifest{}, ErrRemote
		}
		if _, ok := reserved[p.Name]; !ok {
			parameters = append(parameters, raw)
		}
	}
	for _, name := range []string{"repository", "commit", "branch", "run_id"} {
		raw, _ := json.Marshal(argoParameter{Name: name, Value: reserved[name]})
		parameters = append(parameters, raw)
	}
	arguments["parameters"], _ = json.Marshal(parameters)
	template.Spec["arguments"], _ = json.Marshal(arguments)
	meta := template.Metadata
	if _, team := TeamTemplateName(run.Configuration.Template); !team {
		meta = argoMetadata{}
	}
	meta.Name, meta.Namespace = run.WorkflowName, run.Configuration.Namespace
	meta.UID, meta.ResourceVersion = "", ""
	if meta.Labels == nil {
		meta.Labels = map[string]string{}
	}
	if meta.Annotations == nil {
		meta.Annotations = map[string]string{}
	}
	meta.Labels["rock.dev/run-id"] = runID
	meta.Labels["rock.dev/team-id"] = run.TeamID.String()
	meta.Labels["rock.dev/project-id"] = run.ProjectID.String()
	meta.Annotations["rock.dev/template"] = run.Configuration.Template
	meta.Annotations["rock.dev/template-version"] = template.Metadata.UID + ":" + template.Metadata.ResourceVersion
	return workflowManifest{APIVersion: "argoproj.io/v1alpha1", Kind: "Workflow", Metadata: meta, Spec: template.Spec}, nil
}

func (a *ArgoClient) Preview(ctx context.Context, in Input) (workflowManifest, string, error) {
	t, err := a.template(ctx, in)
	warning := ""
	if err != nil {
		if !errors.Is(err, ErrTemplateInvalid) || len(t.Spec) == 0 {
			return workflowManifest{}, "", err
		}
		warning = TemplateErrorMessage(err)
	}
	in.Run.WorkflowName = "rock-ci-<run-id-without-hyphens>"
	in.Run.Branch = "<branch>"
	in.Run.Commit = "<commit-sha>"
	m, err := buildManifest(in.Run, t, "<run-id>")
	return m, warning, err
}

type previewTask struct {
	Name string `json:"name"`
}

type previewInput struct {
	Name      string          `json:"name"`
	Value     json.RawMessage `json:"value"`
	Default   json.RawMessage `json:"default"`
	ValueFrom json.RawMessage `json:"valueFrom"`
}

type previewInputs struct {
	Parameters []previewInput `json:"parameters"`
}
type parameterRow struct {
	Name       string          `json:"name"`
	Value      json.RawMessage `json:"value,omitempty"`
	Referenced bool            `json:"referenced,omitempty"`
}
type parameterGroup struct {
	Name string         `json:"name"`
	Rows []parameterRow `json:"rows"`
}

func previewRows(inputs previewInputs, supplied map[string]bool) []parameterRow {
	var rows []parameterRow
	for _, input := range inputs.Parameters {
		if supplied[input.Name] {
			continue
		}
		value := input.Value
		if len(value) == 0 || string(value) == "null" {
			value = input.Default
		}
		rows = append(rows, parameterRow{Name: input.Name, Value: value, Referenced: len(input.ValueFrom) > 0 && string(input.ValueFrom) != "null"})
	}
	return rows
}

func (m workflowManifest) Summary() (any, error) {
	var spec struct {
		Arguments      previewInputs `json:"arguments"`
		Entrypoint     string        `json:"entrypoint"`
		ServiceAccount string        `json:"serviceAccountName,omitempty"`
		Templates      []struct {
			Inputs previewInputs `json:"inputs"`
			Name   string        `json:"name"`
			DAG    *struct {
				Tasks []previewTask `json:"tasks"`
			} `json:"dag,omitempty"`
			Steps [][]previewTask `json:"steps,omitempty"`
		} `json:"templates,omitempty"`
	}
	raw, err := json.Marshal(m.Spec)
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(raw, &spec); err != nil {
		return nil, err
	}
	supplied := map[string]bool{"repository": true, "commit": true, "branch": true, "run_id": true}
	var groups []parameterGroup
	configMapRefs := map[string]map[string]string{}
	global := previewRows(spec.Arguments, supplied)
	if len(global) > 0 {
		groups = append(groups, parameterGroup{"工作流参数", global})
	}
	for _, p := range global {
		supplied[p.Name] = true
	}
	for i, t := range spec.Templates {
		if t.Name == spec.Entrypoint && t.Name != "" {
			for _, input := range t.Inputs.Parameters {
				var source struct {
					ConfigMapKeyRef struct{ Name, Key string }
				}
				if json.Unmarshal(input.ValueFrom, &source) == nil && source.ConfigMapKeyRef.Name != "" && source.ConfigMapKeyRef.Key != "" {
					configMapRefs[input.Name] = map[string]string{"name": source.ConfigMapKeyRef.Name, "key": source.ConfigMapKeyRef.Key}
				}
			}
		}
		if spec.Entrypoint == "" || spec.Entrypoint == t.Name {
			if rows := previewRows(t.Inputs, supplied); len(rows) > 0 {
				groups = append(groups, parameterGroup{t.Name, rows})
			}
		}
		spec.Templates[i].Inputs = previewInputs{}
	}
	spec.Arguments = previewInputs{}
	return map[string]any{"metadata": map[string]string{"name": m.Metadata.Name}, "spec": spec, "parameter_groups": groups, "input_config_map_refs": configMapRefs}, nil
}

func (m workflowManifest) YAML() (string, error) {
	raw, err := json.Marshal(m)
	if err != nil {
		return "", err
	}
	// Preserve scalar types and field ordering when rendering the JSON payload as block YAML.
	var doc yaml.Node
	if err = yaml.Unmarshal(raw, &doc); err != nil {
		return "", err
	}
	var block func(*yaml.Node)
	block = func(n *yaml.Node) {
		n.Style = 0
		for _, child := range n.Content {
			block(child)
		}
	}
	block(&doc)
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err = enc.Encode(&doc); err != nil {
		return "", err
	}
	return buf.String(), nil
}

func decodeWorkflow(data []byte, run Run) (Result, error) {
	var workflow argoWorkflow
	if json.Unmarshal(data, &workflow) != nil || workflow.Metadata.Name != run.WorkflowName || workflow.Metadata.Namespace != run.Configuration.Namespace || workflow.Metadata.Labels["rock.dev/run-id"] != run.ID.String() || workflow.Metadata.Labels["rock.dev/project-id"] != run.ProjectID.String() || workflow.Metadata.Labels["rock.dev/team-id"] != run.TeamID.String() {
		return Result{}, ErrRemote
	}
	if run.WorkflowUID != "" && workflow.Metadata.UID != run.WorkflowUID {
		return Result{}, ErrRemote
	}
	var arguments struct {
		Parameters []argoParameter `json:"parameters"`
	}
	if json.Unmarshal(workflow.Spec["arguments"], &arguments) != nil {
		return Result{}, ErrRemote
	}
	actual := map[string]string{}
	for _, p := range arguments.Parameters {
		actual[p.Name] = p.Value
	}
	if actual["commit"] != run.Commit || actual["repository"] != run.RepositoryURL || actual["branch"] != run.Branch || actual["run_id"] != run.ID.String() {
		return Result{}, ErrRemote
	}
	result := Result{Status: phase(workflow.Status.Phase), Steps: []Step{}, WorkflowUID: workflow.Metadata.UID, TemplateVersion: workflow.Metadata.Annotations["rock.dev/template-version"], StartedAt: validTime(workflow.Status.StartedAt), FinishedAt: validTime(workflow.Status.FinishedAt)}
	if result.Status == "failed" {
		result.ErrorCode = "CI_EXECUTION_FAILED"
	}
	var shutdown string
	_ = json.Unmarshal(workflow.Spec["shutdown"], &shutdown)
	if run.CancelRequested && result.Status == "failed" && shutdown == "Terminate" {
		result.Status = "canceled"
		result.ErrorCode = ""
	}
	if len(workflow.Status.Nodes) > 2000 {
		return Result{}, ErrRemote
	}
	for id, n := range workflow.Status.Nodes {
		step := Step{ID: id, Name: n.DisplayName, Type: n.Type, Status: phase(n.Phase), StartedAt: validTime(n.StartedAt), FinishedAt: validTime(n.FinishedAt)}
		if d := run.Configuration.Dockerfile; d != nil && d.PipelineTemplate == ContainerPipeline && n.Type == "Pod" {
			if n.DisplayName == "check" || n.DisplayName == "build" {
				step.InputContextDigest = contextDigest(n.Inputs)
			}
			if step.Status == "succeeded" && (n.DisplayName == "prepare" || n.DisplayName == "check") {
				step.OutputContextDigest = contextDigest(n.Outputs)
			}
		}
		result.Steps = append(result.Steps, step)
	}
	sort.Slice(result.Steps, func(i, j int) bool {
		a, b := result.Steps[i], result.Steps[j]
		if a.StartedAt != nil && b.StartedAt != nil && !a.StartedAt.Equal(*b.StartedAt) {
			return a.StartedAt.Before(*b.StartedAt)
		}
		return a.ID < b.ID
	})
	var deployedImage string
	var deployedAt *time.Time
	for _, p := range workflow.Status.Outputs.Parameters {
		switch p.Name {
		case "deployed_image":
			if len(p.Value) <= 2048 {
				if _, err := reference.ParseNormalizedNamed(p.Value); err == nil {
					deployedImage = p.Value
				}
			}
		case "deployed_at":
			if at, err := time.Parse(time.RFC3339, p.Value); err == nil {
				deployedAt = validTime(&at)
			}
		}
	}
	result.readArtifactOutputs(workflow.Status.Outputs.Parameters, run.Configuration)
	if result.Status == "succeeded" && deployedImage != "" && deployedAt != nil {
		result.Deployment = &project.ActivityEntry{Value: deployedImage, At: deployedAt.UTC()}
	}
	return result, nil
}

func validTime(value *time.Time) *time.Time {
	if value == nil || value.IsZero() {
		return nil
	}
	return value
}
func phase(value string) string {
	switch value {
	case "Succeeded":
		return "succeeded"
	case "Failed", "Error":
		return "failed"
	case "Skipped", "Omitted":
		return "skipped"
	case "Running":
		return "running"
	default:
		return "pending"
	}
}

func (a *ArgoClient) Cancel(ctx context.Context, in Input) (Result, error) {
	data, err := a.request(ctx, in, http.MethodPut, workflowPath(in.Run)+"/terminate", map[string]string{"namespace": in.Run.Configuration.Namespace, "name": in.Run.WorkflowName}, 8*1024*1024)
	if err != nil {
		return Result{}, err
	}
	return decodeWorkflow(data, in.Run)
}

func (a *ArgoClient) Logs(ctx context.Context, in Input) (string, error) {
	if in.Run.Configuration.Dockerfile != nil {
		return nativeLogs(ctx, in.Run, in.LogOptions)
	}
	if _, err := a.Observe(ctx, in); err != nil {
		return "", err
	}
	data, err := a.request(ctx, in, http.MethodGet, workflowPath(in.Run)+"/log?logOptions.follow=false&logOptions.tailLines=200&logOptions.container=main", nil, 512*1024)
	if err != nil {
		return "", err
	}
	var lines []string
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 4096), 256*1024)
	for scanner.Scan() {
		line := strings.TrimPrefix(scanner.Text(), "data: ")
		if strings.TrimSpace(line) == "" {
			continue
		}
		var entry struct {
			Error  json.RawMessage `json:"error"`
			Result struct {
				Content string `json:"content"`
				PodName string `json:"podName"`
			} `json:"result"`
		}
		if json.Unmarshal([]byte(line), &entry) != nil || (len(entry.Error) > 0 && string(entry.Error) != "null") {
			return "", ErrRemote
		}
		lines = append(lines, entry.Result.PodName+"  "+entry.Result.Content)
	}
	if scanner.Err() != nil {
		return "", ErrRemote
	}
	text := strings.Join(lines, "\n")
	for _, secret := range []string{string(in.Token), strings.TrimPrefix(string(in.Token), "Bearer ")} {
		if secret != "" {
			text = strings.ReplaceAll(text, secret, "[redacted]")
		}
	}
	return text, nil
}
