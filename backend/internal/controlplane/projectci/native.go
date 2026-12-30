package projectci

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"rock/internal/controlplane/credential"
	"rock/internal/controlplane/objectstore"
	oci "rock/internal/controlplane/platformartifact"
)

type Native struct {
	Transfers *objectstore.Transfers
	Store     interface {
		AuthorizeBuild(context.Context, Run) error
		BuildSource(context.Context, Run) ([]byte, error)
		BuildAccess(context.Context, Run) (oci.Access, error)
	}
}

type object = map[string]any

var ansiCodes = regexp.MustCompile(`\x1b\[[0-9;]*m`)

type LogOptions struct {
	Step string
	Tail int
}

func (o LogOptions) Valid() bool {
	return (o.Step == "" || isPodStep(o.Step)) &&
		(o.Tail == 0 || o.Tail == 200 || o.Tail == 500 || o.Tail == 1000)
}

func isPodStep(name string) bool {
	return name == "prepare" || name == "check" || name == "build" || name == "publish"
}

func nativeLogs(ctx context.Context, r Run, opts LogOptions) (string, error) {
	ns := r.Configuration.Namespace
	if r.WorkflowUID == "" || ns != os.Getenv("ROCK_POD_NAMESPACE") || r.WorkflowName != WorkflowName(r.ID) {
		return "", ErrNotFound
	}
	cfg, token, err := credential.PlatformKubeConnection(ns)
	if err != nil {
		return "", ErrRemote
	}
	defer clear(token)
	client, err := cfg.Client()
	if err != nil {
		return "", ErrRemote
	}
	defer client.CloseIdleConnections()
	return (kubeAPI{client, token, cfg.Endpoint}).readRunLogs(ctx, r, opts)
}

func (k kubeAPI) readRunLogs(ctx context.Context, r Run, opts LogOptions) (string, error) {
	if !opts.Valid() {
		return "", ErrInvalid
	}
	if opts.Tail == 0 {
		opts.Tail = 200
	}
	path := "/api/v1/namespaces/" + r.Configuration.Namespace + "/pods"
	b, _, err := k.request(ctx, "GET", path+"?limit=10&labelSelector=workflows.argoproj.io%2Fworkflow%3D"+r.WorkflowName, nil)
	var pods struct {
		Items []struct {
			Metadata struct {
				Name, UID       string
				Annotations     map[string]string
				OwnerReferences []struct {
					UID, Kind, Name string
					Controller      bool
				}
			}
		}
	}
	if err != nil || json.Unmarshal(b, &pods) != nil {
		return "", ErrRemote
	}
	var logs strings.Builder
	seen := make(map[string]bool)
	for _, step := range r.Steps {
		if step.Type != "Pod" || step.ID == "" || !isPodStep(step.Name) ||
			(opts.Step != "" && opts.Step != step.Name) || seen[step.Name] {
			continue
		}
		for _, pod := range pods.Items {
			m := pod.Metadata
			if m.UID == "" || len(m.OwnerReferences) != 1 || m.Annotations["workflows.argoproj.io/node-id"] != step.ID || !resourceName.MatchString(m.Name) {
				continue
			}
			ref := m.OwnerReferences[0]
			if !ref.Controller || ref.Kind != "Workflow" || ref.UID != r.WorkflowUID || ref.Name != r.WorkflowName {
				continue
			}
			logPath := fmt.Sprintf("%s/%s/log?container=main&tailLines=%d&limitBytes=524288", path, m.Name, opts.Tail)
			data, status, err := k.request(ctx, "GET", logPath, nil)
			if err != nil {
				if status == 400 || status == 404 {
					continue
				}
				return "", ErrRemote
			}
			check, _, err := k.request(ctx, "GET", path+"/"+m.Name, nil)
			var after struct{ Metadata struct{ UID string } }
			if err != nil || json.Unmarshal(check, &after) != nil || after.Metadata.UID != m.UID {
				return "", ErrRemote
			}
			seen[step.Name] = true
			if opts.Step == "" {
				fmt.Fprintf(&logs, "[%s]\n", step.Name)
			}
			if len(data) == 0 && r.Terminal() {
				logs.WriteString("此步骤没有日志输出。\n")
			} else {
				logs.Write(ansiCodes.ReplaceAll(data, nil))
				if len(data) > 0 && data[len(data)-1] != '\n' {
					logs.WriteByte('\n')
				}
			}
			break
		}
	}
	if len(seen) == 0 && r.Terminal() {
		return "工作流日志已清理或不可用。", nil
	}
	return logs.String(), nil
}

const chunkSize = 700 << 10

func buildWorkflow(r Run, chunks int) object {
	cfg := r.Configuration
	d := cfg.Dockerfile
	sources := []object{}
	for i := 0; i < chunks; i++ {
		sources = append(sources, object{"secret": object{"name": fmt.Sprintf("%s-src-%02d", r.WorkflowName, i)}})
	}
	labels := map[string]string{"workflows.argoproj.io/controller-instanceid": "rock-ci", "rock.dev/run-id": r.ID.String(), "rock.dev/project-id": r.ProjectID.String(), "rock.dev/team-id": r.TeamID.String()}
	args := workflowArguments(r)
	if d.PipelineTemplate == ContainerPipeline {
		return object{"apiVersion": "argoproj.io/v1alpha1", "kind": "Workflow",
			"metadata": object{"name": r.WorkflowName, "namespace": cfg.Namespace, "labels": labels, "annotations": object{"rock.dev/template-version": "1", "rock.dev/pipeline-digest": d.PipelineDigest}},
			"spec":     object{"workflowTemplateRef": object{"name": pipelineRef}, "arguments": object{"parameters": args}}}
	}
	build := object{"name": "build", "metadata": object{"labels": object{"rock.dev/step": "build"}},
		"volumes": []object{{"name": "source", "projected": object{"sources": sources}}},
		"container": object{"image": d.Builder, "command": []string{"/busybox/sh", "-ec"}, "args": []string{`/busybox/cat /source/part* > /kaniko/context.tar.gz
set -- --dockerfile=Dockerfile --context=tar:///kaniko/context.tar.gz --no-push --destination=rock-local:ci --tar-path=/output/image.tar --ignore-path=/source --ignore-path=/output
if [ -f /kaniko/build ]; then exec /busybox/sh /kaniko/build "$@"; fi
exec /kaniko/executor "$@"`},
			"resources":       object{"limits": object{"cpu": "2", "memory": "2Gi", "ephemeral-storage": "4Gi"}},
			"securityContext": object{"allowPrivilegeEscalation": false},
			"volumeMounts":    []object{{"name": "source", "mountPath": "/source", "readOnly": true}, {"name": "output", "mountPath": "/output"}}}}
	version := "1"
	if d.ContextBucket != "" {
		version = "2"
		build["metadata"] = object{"labels": object{"rock.dev/step": "build", "rock.dev/project-id": r.ProjectID.String()}}
		build["volumes"] = []object{{"name": "source", "emptyDir": object{"sizeLimit": "65Mi"}}, {"name": "transfer", "secret": object{"secretName": r.WorkflowName + "-context"}}}
		build["initContainers"] = []object{{"name": "fetch-context", "image": d.Publisher, "command": []string{"/rock-server", "ci-fetch"},
			"securityContext": object{"runAsNonRoot": true, "runAsUser": 65532, "allowPrivilegeEscalation": false, "readOnlyRootFilesystem": true, "capabilities": object{"drop": []string{"ALL"}}},
			"volumeMounts":    []object{{"name": "source", "mountPath": "/source"}, {"name": "transfer", "mountPath": "/transfer", "readOnly": true}}}}
	}
	out := func(name, file string) object {
		return object{"name": name, "globalName": name, "valueFrom": object{"path": "/tmp/" + file}}
	}
	publish := object{"name": "publish", "outputs": object{"parameters": []object{out("artifact_reference", "reference"), out("artifact_digest", "digest")}},
		"volumes": []object{{"name": "auth", "secret": object{"secretName": r.WorkflowName + "-push"}}, {"name": "tmp", "emptyDir": object{}}},
		"container": object{"image": d.Publisher, "command": []string{"/rock-server", "ci-publish"},
			"env":             []object{{"name": "REGISTRY", "value": "https://" + cfg.Environment["registry"]}, {"name": "TARGET", "value": d.Target}},
			"securityContext": object{"allowPrivilegeEscalation": false, "readOnlyRootFilesystem": true, "capabilities": object{"drop": []string{"ALL"}}},
			"volumeMounts":    []object{{"name": "output", "mountPath": "/output", "readOnly": true}, {"name": "auth", "mountPath": "/auth", "readOnly": true}, {"name": "tmp", "mountPath": "/tmp"}}}}
	return object{"apiVersion": "argoproj.io/v1alpha1", "kind": "Workflow", "metadata": object{"name": r.WorkflowName, "namespace": cfg.Namespace, "labels": labels, "annotations": object{"rock.dev/template-version": version}}, "spec": object{
		"entrypoint": "ci", "arguments": object{"parameters": args}, "activeDeadlineSeconds": 1200, "ttlStrategy": object{"secondsAfterCompletion": 3600}, "volumeClaimGC": object{"strategy": "OnWorkflowCompletion"},
		"serviceAccountName": "rock-workflow-executor", "automountServiceAccountToken": false, "executor": object{"serviceAccountName": "rock-workflow-executor"},
		"volumeClaimTemplates": []object{{"metadata": object{"name": "output"}, "spec": object{"accessModes": []string{"ReadWriteOnce"}, "resources": object{"requests": object{"storage": "2Gi"}}}}},
		"templates":            []object{{"name": "ci", "steps": [][]object{{{"name": "build", "template": "build"}}, {{"name": "publish", "template": "publish"}}}}, build, publish}}}
}

type kubeAPI struct {
	client   *http.Client
	token    []byte
	endpoint string
}

func (k kubeAPI) request(ctx context.Context, method, path string, body any) ([]byte, int, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return nil, 0, ErrInvalid
	}
	if body == nil {
		data = nil
	}
	req, err := http.NewRequestWithContext(ctx, method, k.endpoint+path, bytes.NewReader(data))
	if err != nil {
		return nil, 0, ErrInvalid
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(k.token)))
	req.Header.Set("Content-Type", "application/json")
	if method == "PATCH" {
		req.Header.Set("Content-Type", "application/merge-patch+json")
	}
	resp, err := k.client.Do(req)
	if err != nil {
		return nil, 0, ErrRemote
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return nil, resp.StatusCode, ErrRemote
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return b, resp.StatusCode, err
}

func (k kubeAPI) secret(ctx context.Context, r Run, uid, suffix string, data map[string][]byte) error {
	name := r.WorkflowName + suffix
	base := "/api/v1/namespaces/" + r.Configuration.Namespace + "/secrets"
	meta := object{"name": name, "ownerReferences": []object{{"apiVersion": "argoproj.io/v1alpha1", "kind": "Workflow", "name": r.WorkflowName, "uid": uid}}}
	_, code, err := k.request(ctx, "POST", base, object{"apiVersion": "v1", "kind": "Secret", "immutable": true, "metadata": meta, "data": data})
	if code != 409 {
		return err
	}
	b, _, err := k.request(ctx, "GET", base+"/"+name, nil)
	var current struct {
		Metadata  struct{ OwnerReferences []struct{ UID string } }
		Data      map[string][]byte
		Immutable bool
	}
	if err != nil || json.Unmarshal(b, &current) != nil || !current.Immutable || len(current.Metadata.OwnerReferences) != 1 || current.Metadata.OwnerReferences[0].UID != uid || len(current.Data) != len(data) {
		return ErrCredential
	}
	for key, value := range data {
		if !bytes.Equal(current.Data[key], value) {
			return ErrCredential
		}
	}
	return nil
}

func buildFailure(res Result, message string) (Result, error) {
	now := time.Now().UTC()
	res.ContextPending = false
	res.FinishedAt = &now
	res.Status = "failed"
	res.ErrorCode = "CI_EXECUTION_FAILED"
	res.ErrorMessage = message
	if res.Steps == nil {
		res.Steps = []Step{}
	}
	return res, nil
}

func (n Native) Reconcile(ctx context.Context, in Input) (Result, error) {
	r := in.Run
	ns := r.Configuration.Namespace
	d := r.Configuration.Dockerfile
	if n.Store == nil || d == nil || !BuildEnabled(r.ProjectID) || ns != os.Getenv("ROCK_POD_NAMESPACE") || r.WorkflowName != WorkflowName(r.ID) {
		return Result{}, ErrNotConfigured
	}
	useS3 := d.ContextBucket != ""
	if useS3 && d.ContextBucket != n.Transfers.Bucket() {
		return Result{}, ErrNotConfigured
	}
	cfg, token, err := credential.PlatformKubeConnection(ns)
	if err != nil {
		return Result{}, ErrRemote
	}
	defer clear(token)
	client, err := cfg.Client()
	if err != nil {
		return Result{}, ErrRemote
	}
	defer client.CloseIdleConnections()
	return n.reconcileWorkflow(ctx, in, kubeAPI{client, token, cfg.Endpoint})
}

func (n Native) reconcileWorkflow(ctx context.Context, in Input, k kubeAPI) (Result, error) {
	r := in.Run
	ns := r.Configuration.Namespace
	d := r.Configuration.Dockerfile
	useS3 := d.ContextBucket != ""
	canDispatch := func() bool {
		return ctx.Err() == nil && (in.CanDispatch == nil || in.CanDispatch(ctx))
	}
	cleanup := func() {
		if useS3 {
			cleanupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			defer cancel()
			if err := n.Transfers.Remove(cleanupCtx, transferKey(r)); err != nil {
				slog.Warn("CI context cleanup deferred to bucket expiry", "run_id", r.ID)
			}
		}
	}
	base := "/apis/argoproj.io/v1alpha1/namespaces/" + ns + "/workflows"
	path := base + "/" + r.WorkflowName
	raw, code, err := k.request(ctx, "GET", path, nil)
	if code == 404 {
		if r.WorkflowUID != "" {
			cleanup()
			return buildFailure(r.Result, "已绑定的 Workflow 不存在。")
		}
		if r.CancelRequested {
			now := time.Now().UTC()
			return Result{Status: "canceled", Steps: []Step{}, FinishedAt: &now}, nil
		}
		if d.PipelineTemplate != "" {
			if e := k.checkPipeline(ctx, r); e == ErrPlanChanged {
				return buildFailure(r.Result, "流水线模板缺失、不可读取或版本不一致，请联系平台管理员。")
			} else if e != nil {
				return Result{}, e
			}
		}
		chunks := 0
		if useS3 {
			// Only the legacy projected volume needs the chunk count at creation.
			if n.Store.AuthorizeBuild(ctx, r) != nil {
				return buildFailure(r.Result, "构建授权已失效。")
			}
		} else {
			src, e := n.Store.BuildSource(ctx, r)
			defer clear(src)
			if e != nil || len(src) == 0 || len(src) > d.MaxCompressedBytes() {
				return buildFailure(r.Result, "源码、目录或授权已失效，或压缩上下文超过试点限制。")
			}
			chunks = (len(src) + chunkSize - 1) / chunkSize
		}
		if !canDispatch() {
			return r.Result, nil
		}
		raw, code, err = k.request(ctx, "POST", base, buildWorkflow(r, chunks))
		if code == 422 || code == 403 {
			return buildFailure(r.Result, "Kubernetes 拒绝创建构建工作流。")
		}
	}
	if err != nil {
		return Result{}, err
	}
	var wf argoWorkflow
	if json.Unmarshal(raw, &wf) != nil || wf.Metadata.UID == "" {
		return Result{}, ErrRemote
	}
	if r.WorkflowUID != "" && r.WorkflowUID != wf.Metadata.UID {
		cleanup()
		return buildFailure(r.Result, "已绑定的 Workflow 已被替换，停止跟踪同名任务。")
	}
	res, err := decodeWorkflow(raw, r)
	if err != nil || !matchesWorkflow(wf, r) {
		return Result{}, ErrRemote
	}
	terminal := (Run{Result: res}).Terminal()
	if !terminal && r.WorkflowUID == "" {
		// Commit the UID through the leased outbox before handing any input
		// to this Workflow. Older pinned runs have already received theirs.
		res.ContextPending = true
		return res, nil
	}
	if !terminal && !canDispatch() {
		return r.Result, nil
	}
	stop := func() error {
		if string(wf.Spec["shutdown"]) == `"Terminate"` {
			return nil
		}
		if wf.Metadata.ResourceVersion == "" {
			return ErrRemote
		}
		_, _, err := k.request(ctx, "PATCH", path, object{"metadata": object{"resourceVersion": wf.Metadata.ResourceVersion, "uid": res.WorkflowUID}, "spec": object{"shutdown": "Terminate"}})
		return err
	}
	if !terminal && r.CancelRequested {
		return res, stop()
	}
	if !terminal && r.ContextPending {
		if d.PipelineTemplate != "" {
			if e := k.checkPipeline(ctx, r); e == ErrPlanChanged {
				if err := stop(); err != nil {
					return Result{}, err
				}
				cleanup()
				return buildFailure(res, "流水线模板已变更，停止交付构建上下文。")
			} else if e != nil {
				return Result{}, e
			}
		}
		src, err := n.Store.BuildSource(ctx, r)
		defer clear(src)
		if !canDispatch() {
			return r.Result, nil
		}
		if err != nil || len(src) == 0 || len(src) > d.MaxCompressedBytes() {
			if err = stop(); err != nil {
				return Result{}, err
			}
			cleanup()
			return buildFailure(res, "无法恢复指定的源码版本。")
		}
		if useS3 {
			var obj struct {
				Metadata struct{ CreationTimestamp time.Time }
			}
			version := "2"
			if d.PipelineTemplate == ContainerPipeline {
				version = "1"
			}
			if json.Unmarshal(raw, &obj) != nil || obj.Metadata.CreationTimestamp.IsZero() || res.TemplateVersion != version {
				return Result{}, ErrRemote
			}
			url, e := n.Transfers.Stage(ctx, transferKey(r), src, obj.Metadata.CreationTimestamp)
			if e != nil {
				return Result{}, ErrTransfer
			}
			if !canDispatch() {
				return r.Result, nil
			}
			err = k.secret(ctx, r, res.WorkflowUID, "-context", map[string][]byte{"url": []byte(url), "sha256": fmt.Appendf(nil, "%x", sha256.Sum256(src))})
			if err != nil {
				return Result{}, err
			}
			return res, nil
		}
		for i := 0; len(src) > 0; i++ {
			if !canDispatch() {
				return r.Result, nil
			}
			size := min(len(src), chunkSize)
			if err = k.secret(ctx, r, res.WorkflowUID, fmt.Sprintf("-src-%02d", i), map[string][]byte{fmt.Sprintf("part%02d", i): src[:size]}); err != nil {
				return Result{}, err
			}
			src = src[size:]
		}
	}
	built := false
	for _, s := range res.Steps {
		if s.Type == "Pod" && s.Name == "build" && s.Status == "succeeded" {
			built = true
		}
	}
	if !terminal && built {
		a, err := n.Store.BuildAccess(ctx, r)
		defer clear(a.Password)
		if !canDispatch() {
			return r.Result, nil
		}
		if err != nil {
			if err = stop(); err != nil {
				return Result{}, err
			}
			cleanup()
			return buildFailure(res, "推送授权失效。")
		}
		if err = k.secret(ctx, r, res.WorkflowUID, "-push", map[string][]byte{"username": []byte(a.Username), "password": a.Password}); err != nil {
			return Result{}, err
		}
	}
	if terminal {
		cleanup()
		// The Workflow TTL is also a backstop if the server is interrupted.
		chunks := 8
		if useS3 {
			chunks = 1
		}
		for i := -1; i < chunks; i++ {
			suffix := fmt.Sprintf("-src-%02d", i)
			if i < 0 {
				suffix = "-push"
			} else if useS3 {
				suffix = "-context"
			}
			secret := "/api/v1/namespaces/" + ns + "/secrets/" + r.WorkflowName + suffix
			b, status, e := k.request(ctx, "GET", secret, nil)
			if status == 404 && i >= 0 {
				break
			}
			var v struct {
				Metadata struct {
					UID             string
					OwnerReferences []struct{ UID string }
				}
			}
			if e == nil && json.Unmarshal(b, &v) == nil && len(v.Metadata.OwnerReferences) == 1 && v.Metadata.OwnerReferences[0].UID == res.WorkflowUID {
				k.request(ctx, "DELETE", secret, object{"preconditions": object{"uid": v.Metadata.UID}})
			}
		}
		if res.Status == "succeeded" {
			if res.ArtifactStatus != ArtifactCandidate || res.ArtifactReference != d.Target {
				return buildFailure(res, "工作流未返回预期镜像和摘要。")
			}
			a, e := n.Store.BuildAccess(ctx, r)
			defer clear(a.Password)
			if e != nil || a.VerifyImage(ctx, d.Target, res.ArtifactDigest) != nil {
				return buildFailure(res, "无法在制品仓库核验目标镜像摘要。")
			}
		}
	}
	return res, nil
}
