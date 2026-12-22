// Package resources reads the local Kubernetes cluster independently of delivery credentials.
package resources

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"time"

	"github.com/google/uuid"
	"rock/internal/controlplane/credential"
)

var (
	ErrDenied             = errors.New("namespace not granted")
	ErrSecretMetadata     = errors.New("secret metadata not granted")
	ErrLogsDisabled       = errors.New("pod logs not granted")
	ErrMetricsUnavailable = errors.New("pod metrics unavailable")
	ErrRBAC               = errors.New("resource reader denied")
	ErrChanged            = errors.New("namespace replaced")
	ErrKind               = errors.New("unsupported resource kind")
	ErrUnavailable        = errors.New("resource reader unavailable")
	ErrLimit              = errors.New("resource list exceeds limit")
	namespaceName         = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)
)

type Reader struct {
	policy         string
	endpoint       string
	serviceAccount string
}

func New(policy string) *Reader {
	return &Reader{policy: policy, endpoint: "https://kubernetes.default.svc", serviceAccount: "/var/run/secrets/kubernetes.io/serviceaccount"}
}

type grant struct {
	Team           uuid.UUID `json:"team_id"`
	Namespace      string    `json:"namespace"`
	UID            uuid.UUID `json:"uid"`
	SecretMetadata bool      `json:"secret_metadata"`
	Logs           bool      `json:"logs"`
}

// Reopen projected files on each request so rotations and revocations are observed.
func (r *Reader) grants(team uuid.UUID) (map[string]grant, error) {
	// An unconfigured installation has no grants. A configured but unreadable file is an error.
	if r.policy == "" {
		return map[string]grant{}, nil
	}
	raw, err := os.ReadFile(r.policy)
	if err != nil || len(raw) > 1<<20 {
		return nil, ErrUnavailable
	}
	var grants []grant
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&grants) != nil || grants == nil || d.Decode(new(any)) != io.EOF {
		return nil, ErrUnavailable
	}
	seen := map[string]bool{}
	out := map[string]grant{}
	for _, g := range grants {
		if g.Team == uuid.Nil || g.UID == uuid.Nil || len(g.Namespace) > 63 || !namespaceName.MatchString(g.Namespace) || seen[g.Namespace] {
			return nil, ErrUnavailable
		}
		seen[g.Namespace] = true
		if g.Team == team {
			out[g.Namespace] = g
		}
	}
	return out, nil
}

func (r *Reader) Namespaces(team uuid.UUID) ([]string, error) {
	grants, err := r.grants(team)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(grants))
	for name := range grants {
		names = append(names, name)
	}
	sort.Strings(names)
	return names, nil
}

type connection struct {
	client   *http.Client
	endpoint string
	token    []byte
}

func (r *Reader) connect(ns string) (*connection, error) {
	ca, err := os.ReadFile(r.serviceAccount + "/ca.crt")
	if err != nil || len(ca) == 0 {
		return nil, ErrUnavailable
	}
	cfg := credential.KubeConfig{Endpoint: r.endpoint, Namespace: ns, CAPEM: string(ca)}
	client, err := cfg.Client()
	if err != nil {
		return nil, ErrUnavailable
	}
	token, err := os.ReadFile(r.serviceAccount + "/token")
	if err != nil || len(bytes.TrimSpace(token)) == 0 {
		return nil, ErrUnavailable
	}
	return &connection{client: client, endpoint: r.endpoint, token: bytes.TrimSpace(token)}, nil
}

const metadataList = "application/json;as=PartialObjectMetadataList;g=meta.k8s.io;v=v1"

func (c *connection) get(ctx context.Context, path, accept string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.endpoint+path, nil)
	if err != nil {
		return ErrUnavailable
	}
	req.Header.Set("Authorization", "Bearer "+string(c.token))
	req.Header.Set("Accept", accept)
	res, err := c.client.Do(req)
	if err != nil {
		return ErrUnavailable
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case 401, 403:
		return ErrRBAC
	case 404, 410:
		return ErrChanged
	case 200:
	default:
		return ErrUnavailable
	}
	const limit = 8 << 20
	body, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	defer clear(body)
	if len(body) > limit {
		return ErrLimit
	}
	if err != nil || json.Unmarshal(body, out) != nil {
		return ErrUnavailable
	}
	return nil
}

func (c *connection) verify(ctx context.Context, ns string, uid uuid.UUID) error {
	var namespace struct {
		Metadata struct {
			Name              string
			UID               uuid.UUID
			DeletionTimestamp *string
		}
		Status struct{ Phase string }
	}
	if err := c.get(ctx, "/api/v1/namespaces/"+ns, "application/json", &namespace); err != nil {
		return err
	}
	if namespace.Metadata.Name != ns || namespace.Metadata.UID != uid || namespace.Metadata.DeletionTimestamp != nil || namespace.Status.Phase != "Active" {
		return ErrChanged
	}
	return nil
}

// Only collection names in this table may reach the API server. Pagination
// cursors come from Kubernetes, never from browser-supplied URLs.
var workloadGroups = map[string]string{
	"pods": "/api/v1", "deployments": "/apis/apps/v1", "replicasets": "/apis/apps/v1",
	"statefulsets": "/apis/apps/v1", "daemonsets": "/apis/apps/v1",
	"jobs": "/apis/batch/v1", "cronjobs": "/apis/batch/v1",
}

func (r *Reader) List(ctx context.Context, team uuid.UUID, ns, kind string) ([]Workload, error) {
	return readList(ctx, r, team, ns, kind, workloadGroups[kind], object.workload)
}

type identity struct {
	Name, Namespace, CreationTimestamp string
	UID                                uuid.UUID
	DeletionTimestamp                  *string
}

// Keep the namespace fence, paging and revocation checks identical for all lists.
func readList[T, V any](ctx context.Context, r *Reader, team uuid.UUID, ns, kind, group string, project func(T, string) (identity, V)) ([]V, error) {
	if group == "" {
		return nil, ErrKind
	}
	grants, err := r.grants(team)
	if err != nil {
		return nil, err
	}
	access, ok := grants[ns]
	if !ok {
		return nil, ErrDenied
	}
	if kind == "secrets" && !access.SecretMetadata {
		return nil, ErrSecretMetadata
	}
	accept := "application/json"
	if kind == "configmaps" || kind == "secrets" {
		accept = metadataList
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	c, err := r.connect(ns)
	if err != nil {
		return nil, err
	}
	defer c.client.CloseIdleConnections()
	defer clear(c.token)
	if err := c.verify(ctx, ns, access.UID); err != nil {
		return nil, err
	}
	items := []V{}
	path := group + "/namespaces/" + ns + "/" + kind + "?limit=100"
	next := path
	for pages := 0; ; pages++ {
		if pages >= 25 {
			return nil, ErrLimit
		}
		var page struct {
			Kind, APIVersion string
			Metadata         struct{ Continue string }
			Items            []T
		}
		if err := c.get(ctx, next, accept, &page); err != nil {
			return nil, err
		}
		if accept == metadataList && (page.Kind != "PartialObjectMetadataList" || page.APIVersion != "meta.k8s.io/v1") {
			return nil, ErrUnavailable
		}
		if page.Items == nil {
			return nil, ErrUnavailable
		}
		if len(page.Items) > 100 {
			return nil, ErrLimit
		}
		for _, obj := range page.Items {
			id, item := project(obj, kind)
			if id.Namespace != ns || id.UID == uuid.Nil || id.Name == "" {
				return nil, ErrUnavailable
			}
			items = append(items, item)
		}
		if page.Metadata.Continue == "" {
			break
		}
		next = path + "&continue=" + url.QueryEscape(page.Metadata.Continue)
	}
	if err := c.verify(ctx, ns, access.UID); err != nil {
		return nil, err
	}
	current, err := r.grants(team)
	if err != nil {
		return nil, err
	}
	if current[ns].UID != access.UID || (kind == "secrets" && !current[ns].SecretMetadata) {
		return nil, ErrDenied
	}
	return items, nil
}
