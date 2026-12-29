package projectci

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

const ContainerPipeline = "container-build@1"
const pipelineRef = "rock-container-build-v1"

// Only the container pipeline's context digest may cross the node I/O boundary.
// Never retain arbitrary parameters, artifacts, result text or transfer URLs.
func contextDigest(raw json.RawMessage) string {
	var data struct{ Parameters []argoParameter }
	if json.Unmarshal(raw, &data) != nil {
		return ""
	}
	var digest string
	for _, p := range data.Parameters {
		if p.Name != "digest" {
			continue
		}
		if digest != "" || !artifactDigest.MatchString("sha256:"+p.Value) {
			return ""
		}
		digest = "sha256:" + p.Value
	}
	return digest
}

var pipelineResources = [...]string{pipelineRef, "rock-prepare-v1", "rock-check-v1", "rock-build-v1", "rock-publish-v1"}

type PipelineStep struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type PipelineTemplate struct {
	ID      string         `json:"id"`
	Name    string         `json:"name"`
	Version int            `json:"version"`
	Steps   []PipelineStep `json:"steps"`
}

func PipelineTemplates() []PipelineTemplate {
	return []PipelineTemplate{{ContainerPipeline, "标准容器镜像构建", 1, []PipelineStep{
		{"prepare", "获取源码"}, {"check", "构建检查"}, {"build", "构建镜像"}, {"publish", "推送镜像"},
		{"verify", "制品核验"}, {"record", "更新集成记录"},
	}}}
}

// Helm renders both the namespaced resources and their canonical spec hashes.
// Bind the entire set, not just the DAG name, to each saved revision.
func PipelineDigest() string {
	var pinned map[string]string
	if os.Getenv("ROCK_CI_S3_BUCKET") == "" || os.Getenv("ROCK_SOURCE_ROOT") == "" || json.Unmarshal([]byte(os.Getenv("ROCK_CI_TEMPLATE_HASHES")), &pinned) != nil || len(pinned) != len(pipelineResources) {
		return ""
	}
	for _, name := range pipelineResources {
		if !artifactDigest.MatchString("sha256:" + pinned[name]) {
			return ""
		}
	}
	return specDigest(pinned)
}

func specDigest(spec any) string {
	raw, err := json.Marshal(spec)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("sha256:%x", sha256.Sum256(raw))
}

func (k kubeAPI) checkPipeline(ctx context.Context, r Run) error {
	d := r.Configuration.Dockerfile
	if d.PipelineTemplate != ContainerPipeline || r.Configuration.Template != ContainerPipeline || d.ContextBucket == "" || d.PipelineDigest == "" || d.PipelineDigest != PipelineDigest() {
		return ErrPlanChanged
	}
	actual := map[string]string{}
	for _, name := range pipelineResources {
		data, status, err := k.request(ctx, "GET", "/apis/argoproj.io/v1alpha1/namespaces/"+r.Configuration.Namespace+"/workflowtemplates/"+name, nil)
		if status == 404 || status == 403 {
			return ErrPlanChanged
		}
		if err != nil {
			return err
		}
		var item struct{ Spec object }
		if json.Unmarshal(data, &item) != nil || item.Spec == nil {
			return ErrRemote
		}
		actual[name] = strings.TrimPrefix(specDigest(item.Spec), "sha256:")
	}
	if specDigest(actual) != d.PipelineDigest {
		return ErrPlanChanged
	}
	return nil
}

func workflowArguments(r Run) []argoParameter {
	d := r.Configuration.Dockerfile
	args := []argoParameter{{"commit", r.Commit}, {"branch", r.Branch}, {"repository", r.RepositoryURL}, {"run_id", r.ID.String()}, {"target", d.Target}, {"tree", d.Tree}}
	if d.PipelineTemplate == ContainerPipeline {
		args = append(args, argoParameter{"project", r.ProjectID.String()}, argoParameter{"helper", d.Publisher}, argoParameter{"builder", d.Builder}, argoParameter{"registry", "https://" + r.Configuration.Environment["registry"]})
	}
	return args
}

func matchesWorkflow(wf argoWorkflow, r Run) bool {
	var args struct{ Parameters []argoParameter }
	expected := workflowArguments(r)
	if json.Unmarshal(wf.Spec["arguments"], &args) != nil || len(args.Parameters) != len(expected) {
		return false
	}
	for i, p := range expected {
		if args.Parameters[i] != p {
			return false
		}
	}
	d := r.Configuration.Dockerfile
	if d.PipelineTemplate == "" {
		return wf.Spec["workflowTemplateRef"] == nil
	}
	var ref struct {
		Name         string
		ClusterScope bool
	}
	return d.PipelineTemplate == ContainerPipeline && json.Unmarshal(wf.Spec["workflowTemplateRef"], &ref) == nil && !ref.ClusterScope && ref.Name == pipelineRef && wf.Metadata.Annotations["rock.dev/pipeline-digest"] == d.PipelineDigest && wf.Spec["templates"] == nil
}
