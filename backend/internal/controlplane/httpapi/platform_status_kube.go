package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"rock/internal/controlplane/credential"
)

const platformAPI = "https://kubernetes.default.svc"

var serverPodName = regexp.MustCompile(`^[a-z0-9][-a-z0-9]{0,251}[a-z0-9]$`)

type statusCluster struct {
	client              *http.Client
	token               []byte
	namespace, pod, uid string
}

// Ignore legacy endpoint, token and file overrides. Only the server's own
// projected identity can be used, and it is reloaded for each new request.
func openStatusCluster() *statusCluster {
	const mount = "/var/run/secrets/kubernetes.io/serviceaccount/"
	ns, err := os.ReadFile(mount + "namespace")
	if err != nil {
		return nil
	}
	ca, err := os.ReadFile(mount + "ca.crt")
	if err != nil || len(ca) == 0 {
		return nil
	}
	cfg := credential.KubeConfig{Endpoint: platformAPI, Namespace: strings.TrimSpace(string(ns)), CAPEM: string(ca)}
	client, err := cfg.Client()
	if err != nil {
		return nil
	}
	// Follow requests disable the overall client timeout but must still open promptly.
	if transport, ok := client.Transport.(*http.Transport); ok {
		transport.ResponseHeaderTimeout = 5 * time.Second
		transport.TLSHandshakeTimeout = 5 * time.Second
	}
	token, err := os.ReadFile(mount + "token")
	if err != nil || len(bytes.TrimSpace(token)) == 0 {
		return nil
	}
	k := &statusCluster{client: client, token: bytes.TrimSpace(token), namespace: cfg.Namespace}
	name, uid := os.Getenv("ROCK_POD_NAME"), os.Getenv("ROCK_POD_UID")
	id, err := uuid.Parse(uid)
	if k.namespace == os.Getenv("ROCK_POD_NAMESPACE") && serverPodName.MatchString(name) && err == nil && id != uuid.Nil && id.String() == uid {
		k.pod, k.uid = name, uid
	}
	return k
}

func (k *statusCluster) close() {
	if k != nil {
		clear(k.token)
		k.client.CloseIdleConnections()
	}
}

func (k *statusCluster) request(ctx context.Context, path string, review []byte) (*http.Response, error) {
	method := http.MethodGet
	if review != nil {
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, platformAPI+path, bytes.NewReader(review))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+string(k.token))
	if review != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return k.client.Do(req)
}

func (k *statusCluster) read(ctx context.Context, path string, review []byte, out any) int {
	ctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	res, err := k.request(ctx, path, review)
	if err != nil {
		return 503
	}
	defer res.Body.Close()
	if res.StatusCode == 403 || res.StatusCode == 401 {
		return 403
	}
	if res.StatusCode != 200 && !(review != nil && res.StatusCode == 201) {
		return 503
	}
	const limit = 2 << 20
	body, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	defer clear(body)
	if err != nil || len(body) > limit || json.Unmarshal(body, out) != nil {
		return 503
	}
	return 200
}

type platformPermission struct {
	statusCheck
	Scope string `json:"scope"`
	Verb  string `json:"verb"`
	Group string `json:"group"`
}

func (k *statusCluster) review(ctx context.Context, scope, group, resource, verb string) platformPermission {
	result := platformPermission{Scope: scope, Group: group, Verb: verb, statusCheck: checkResult(resource, "unknown", "REVIEW_FAILED", time.Time{})}
	if k == nil {
		result.State, result.Reason = "unconfigured", "NO_SERVICE_ACCOUNT"
		return result
	}
	name, sub, _ := strings.Cut(resource, "/")
	attrs := map[string]string{"group": group, "resource": name, "verb": verb}
	if sub != "" {
		attrs["subresource"] = sub
	}
	if scope == "self" {
		if k.pod == "" {
			result.Reason = "NO_POD_IDENTITY"
			return result
		}
		attrs["namespace"], attrs["name"] = k.namespace, k.pod
	}
	body, _ := json.Marshal(gin.H{"apiVersion": "authorization.k8s.io/v1", "kind": "SelfSubjectAccessReview", "spec": gin.H{"resourceAttributes": attrs}})
	var review struct {
		Status struct {
			Allowed         *bool
			Denied          bool
			EvaluationError string
		}
	}
	start := time.Now()
	code := k.read(ctx, "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews", body, &review)
	result.statusCheck = checkResult(resource, "unknown", "REVIEW_FAILED", start)
	s := review.Status
	switch {
	case code == 403:
		result.Reason = "REVIEW_FORBIDDEN"
	case code != 200 || s.Allowed == nil || s.EvaluationError != "" || (*s.Allowed && s.Denied):
	case !*s.Allowed:
		result.State, result.Reason = "degraded", "DENIED"
	default:
		result.State, result.Reason = "ok", "ALLOWED"
	}
	return result
}

func platformClusterCheck(ctx context.Context) statusCheck {
	k := openStatusCluster()
	defer k.close()
	check := k.review(ctx, "cluster", "", "namespaces", "get").statusCheck
	check.Name = "kubernetes"
	return check
}

func platformPermissions(c *gin.Context) {
	k := openStatusCluster()
	defer k.close()
	ctx, cancel := context.WithTimeout(c.Request.Context(), 6*time.Second)
	defer cancel()
	writeSuccess(c, 200, gin.H{"items": k.permissions(ctx)})
}

func (k *statusCluster) permissions(ctx context.Context) []platformPermission {
	var items []platformPermission
	add := func(scope, group, resources, verbs string) {
		for _, resource := range strings.Fields(resources) {
			for _, verb := range strings.Fields(verbs) {
				items = append(items, platformPermission{Scope: scope, Group: group, Verb: verb, statusCheck: statusCheck{Name: resource}})
			}
		}
	}
	add("self", "", "pods pods/log", "get")
	add("cluster", "", "namespaces", "get list create delete")
	add("all", "", "pods/log", "get")
	add("all", "", "pods endpoints events serviceaccounts configmaps services persistentvolumeclaims", "get list watch")
	add("all", "", "configmaps persistentvolumeclaims", "create")
	add("all", "", "services", "create patch")
	add("all", "apps", "deployments replicasets daemonsets statefulsets", "get list watch")
	add("all", "apps", "deployments", "create patch")
	add("all", "apps", "daemonsets statefulsets", "create")
	add("all", "batch", "jobs cronjobs", "get list watch create")
	add("all", "networking.k8s.io", "ingresses", "get list watch create patch")
	add("cluster", "networking.k8s.io", "ingressclasses", "get list")
	add("all", "networking.k8s.io", "networkpolicies", "get list")
	add("all", "discovery.k8s.io", "endpointslices", "get list watch")
	add("all", "autoscaling", "horizontalpodautoscalers", "get list watch")
	add("all", "policy", "poddisruptionbudgets", "get list")
	add("all", "metrics.k8s.io", "pods", "get list")

	// Limit concurrent SSARs and preserve table order. No live mutations.
	var workers sync.WaitGroup
	const parallel = 4
	for worker := range parallel {
		workers.Go(func() {
			for i := worker; i < len(items); i += parallel {
				p := items[i]
				items[i] = k.review(ctx, p.Scope, p.Group, p.Name, p.Verb)
			}
		})
	}
	workers.Wait()
	return items
}
