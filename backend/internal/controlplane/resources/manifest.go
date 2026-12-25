package resources

import (
	"encoding/json"
	"errors"
	"strings"
)

type manifestKind struct{ version, collection string }

var createKinds = map[string]manifestKind{
	"Deployment": {"apps/v1", "deployments"}, "StatefulSet": {"apps/v1", "statefulsets"},
	"DaemonSet": {"apps/v1", "daemonsets"}, "Job": {"batch/v1", "jobs"}, "CronJob": {"batch/v1", "cronjobs"},
	"Service": {"v1", "services"}, "Ingress": {"networking.k8s.io/v1", "ingresses"},
	"ConfigMap": {"v1", "configmaps"}, "Secret": {"v1", "secrets"},
	"PersistentVolumeClaim": {"v1", "persistentvolumeclaims"},
}

type objectMap = map[string]any

func child(o objectMap, key string) objectMap {
	m, _ := o[key].(objectMap)
	return m
}

func only(m objectMap, keys string) bool {
	for key := range m {
		if key == "" || strings.Contains(key, " ") || !strings.Contains(" "+keys+" ", " "+key+" ") {
			return false
		}
	}
	return true
}

// Do not forward alternate spellings of typed Kubernetes fields. Arbitrary map keys
// (labels and data) are values, not API fields.
func canonicalFields(v any, depth int) bool {
	if depth > 48 {
		return false
	}
	switch x := v.(type) {
	case objectMap:
		seen := make(map[string]bool, len(x))
		for k, value := range x {
			fold := strings.ToLower(k)
			if k == "" || k[0] < 'a' || k[0] > 'z' || seen[fold] {
				return false
			}
			seen[fold] = true
			for _, c := range k {
				if c > 127 {
					return false
				}
			}
			switch fold {
			case "data", "stringdata", "binarydata", "labels", "matchlabels", "selector", "requests", "limits", "nodeselector":
				continue
			case "annotations", "ownerreferences", "finalizers", "volumeclaimtemplates":
				return false
			}
			if !canonicalFields(value, depth+1) {
				return false
			}
		}
	case []any:
		for _, value := range x {
			if !canonicalFields(value, depth+1) {
				return false
			}
		}
	}
	return true
}

// Only strip known server state at its exact path. Keys with the same names
// under data, labels or spec can be part of the user's configuration.
func normalizeManifest(doc objectMap) []string {
	var removed []string
	remove := func(obj objectMap, key, path string) {
		if _, ok := obj[key]; ok {
			delete(obj, key)
			removed = append(removed, path)
		}
	}
	remove(doc, "status", "status")
	meta := child(doc, "metadata")
	for _, key := range []string{"uid", "resourceVersion", "generation", "creationTimestamp", "managedFields", "selfLink", "deletionTimestamp", "deletionGracePeriodSeconds"} {
		remove(meta, key, "metadata."+key)
	}
	if annotations := child(meta, "annotations"); annotations != nil {
		for _, key := range []string{"kubectl.kubernetes.io/last-applied-configuration", "deployment.kubernetes.io/revision"} {
			remove(annotations, key, "metadata.annotations["+key+"]")
		}
		if len(annotations) == 0 {
			delete(meta, "annotations")
		}
	}
	return removed
}

func prepareManifest(doc objectMap, g Grant) (CreationItem, []byte, error) {
	kind, _ := doc["kind"].(string)
	t, ok := createKinds[kind]
	if !ok || doc["apiVersion"] != t.version {
		return CreationItem{}, nil, errors.New("不支持该 kind 或 apiVersion")
	}
	meta := child(doc, "metadata")
	name, _ := meta["name"].(string)
	item := CreationItem{Kind: kind, Collection: t.collection}
	if !validObjectName(name) {
		return item, nil, errors.New("请指定有效的 metadata.name")
	}
	item.Name = name
	if ns, present := meta["namespace"]; present && ns != g.Namespace {
		return item, nil, errors.New("metadata.namespace 与所选 Namespace 不一致")
	}
	item.Removed = normalizeManifest(doc)
	for _, key := range []string{"ownerReferences", "finalizers", "annotations"} {
		if _, present := meta[key]; present {
			return item, nil, errors.New("不支持 metadata." + key + "，请核对并手动移除此字段")
		}
	}
	if !only(meta, "name namespace labels") {
		return item, nil, errors.New("metadata 中存在不支持的字段，仅允许 name、namespace 和 labels")
	}
	if !only(doc, "apiVersion kind metadata spec data stringData binaryData type immutable") || !canonicalFields(doc, 0) {
		return item, nil, errors.New("请检查清单字段拼写和大小写，模板不支持注解、所有者引用、终结器及卷声明模板")
	}
	meta["namespace"] = g.Namespace
	spec := child(doc, "spec")
	switch kind {
	case "Secret":
		if typ := doc["type"]; typ != nil && typ != "Opaque" {
			return item, nil, errors.New("仅支持 Opaque Secret")
		}
	case "Service":
		if len(name) > 63 || strings.Contains(name, ".") {
			return item, nil, errors.New("Service 名称不能包含点号，长度不能超过 63 个字符")
		}
		if typ := spec["type"]; typ != nil && typ != "ClusterIP" || !only(spec, "type ports selector clusterIP sessionAffinity publishNotReadyAddresses") || (spec["clusterIP"] != nil && spec["clusterIP"] != "None") {
			return item, nil, errors.New("仅支持自动分配地址的 ClusterIP 或无头服务")
		}
	case "PersistentVolumeClaim":
		if !only(spec, "accessModes resources storageClassName volumeMode") {
			return item, nil, errors.New("仅支持新建卷，不允许绑定已有卷或数据源")
		}
	case "ConfigMap", "Ingress":
	default:
		if kind == "CronJob" {
			spec = child(child(spec, "jobTemplate"), "spec")
		}
		if !safeTemplate(child(spec, "template")) {
			return item, nil, errors.New("Pod 模板不符合创建限制，请检查容器、服务账号、挂载及安全上下文")
		}
	}
	data, err := json.Marshal(doc)
	return item, data, err
}

// Workloads must not inherit the control-plane identity or mount existing credentials.
func safeTemplate(template objectMap) bool {
	pod := child(template, "spec")
	if !only(template, "metadata spec") || !only(child(template, "metadata"), "labels") ||
		child(child(template, "metadata"), "labels")["app.kubernetes.io/name"] == "rock" ||
		!only(pod, "containers initContainers restartPolicy terminationGracePeriodSeconds automountServiceAccountToken volumes securityContext dnsPolicy affinity nodeSelector tolerations topologySpreadConstraints enableServiceLinks") ||
		(pod["automountServiceAccountToken"] != nil && pod["automountServiceAccountToken"] != false) ||
		!only(child(pod, "securityContext"), "runAsNonRoot runAsUser runAsGroup fsGroup seccompProfile") {
		return false
	}
	if policy := child(child(pod, "securityContext"), "seccompProfile"); policy != nil && policy["type"] != "RuntimeDefault" {
		return false
	}
	containers, _ := pod["containers"].([]any)
	if len(containers) == 0 {
		return false
	}
	pod["automountServiceAccountToken"] = false
	volumes, _ := pod["volumes"].([]any)
	for _, v := range volumes {
		vol, _ := v.(objectMap)
		if !only(vol, "name emptyDir configMap") {
			return false
		}
	}
	for _, key := range []string{"containers", "initContainers"} {
		list, _ := pod[key].([]any)
		for _, entry := range list {
			c, _ := entry.(objectMap)
			if c == nil || !only(c, "name image imagePullPolicy command args workingDir ports env resources volumeMounts securityContext readinessProbe livenessProbe startupProbe restartPolicy") {
				return false
			}
			sec := child(c, "securityContext")
			if !only(sec, "runAsUser runAsGroup runAsNonRoot readOnlyRootFilesystem allowPrivilegeEscalation privileged capabilities seccompProfile") || sec["privileged"] == true || sec["allowPrivilegeEscalation"] == true || !only(child(sec, "capabilities"), "drop") {
				return false
			}
			if policy := child(sec, "seccompProfile"); policy != nil && policy["type"] != "RuntimeDefault" {
				return false
			}
			if sec == nil {
				sec = objectMap{}
				c["securityContext"] = sec
			}
			sec["allowPrivilegeEscalation"] = false
			sec["capabilities"] = objectMap{"drop": []string{"ALL"}}
			ports, _ := c["ports"].([]any)
			for _, v := range ports {
				p, _ := v.(objectMap)
				if !only(p, "name containerPort protocol") {
					return false
				}
			}
			env, _ := c["env"].([]any)
			for _, v := range env {
				e, _ := v.(objectMap)
				if !only(e, "name value valueFrom") || !only(child(e, "valueFrom"), "fieldRef configMapKeyRef resourceFieldRef") {
					return false
				}
			}
			for _, probe := range []string{"livenessProbe", "readinessProbe", "startupProbe"} {
				p := child(c, probe)
				if !only(p, "exec httpGet tcpSocket grpc initialDelaySeconds timeoutSeconds periodSeconds successThreshold failureThreshold terminationGracePeriodSeconds") ||
					!only(child(p, "httpGet"), "path port scheme httpHeaders") || !only(child(p, "tcpSocket"), "port") {
					return false
				}
			}
		}
	}
	return true
}
