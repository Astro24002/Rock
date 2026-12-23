// Package resources reads the local Kubernetes cluster independently of delivery credentials.
package resources

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	ErrMetricsUnavailable = errors.New("pod metrics unavailable")
	ErrRBAC               = errors.New("resource reader denied")
	ErrLogRBAC            = fmt.Errorf("pods/log: %w", ErrRBAC)
	ErrPreviousLog        = errors.New("previous container log unavailable")
	ErrLogPending         = errors.New("container log not ready")
	ErrChanged            = errors.New("namespace replaced")
	ErrKind               = errors.New("unsupported resource kind")
	ErrUnavailable        = errors.New("resource reader unavailable")
	ErrLimit              = errors.New("resource list exceeds limit")
	namespaceName         = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)
)

type Reader struct {
	source         GrantSource
	policy         string
	endpoint       string
	serviceAccount string
}

func New(policy string) *Reader {
	return &Reader{policy: policy, endpoint: "https://kubernetes.default.svc", serviceAccount: "/var/run/secrets/kubernetes.io/serviceaccount"}
}

type GrantSource interface {
	NamespaceGrants(context.Context, uuid.UUID) ([]Grant, error)
}

func NewManaged(source GrantSource) *Reader {
	r := New("")
	r.source = source
	return r
}

type Grant struct {
	Team        uuid.UUID  `json:"team_id" gorm:"column:team_id"`
	Namespace   string     `json:"namespace" gorm:"primaryKey"`
	UID         uuid.UUID  `json:"uid" gorm:"uniqueIndex"`
	Environment *uuid.UUID `json:"environment_id,omitempty" gorm:"column:environment_id"`
	Revision    uuid.UUID  `json:"revision"`
}

func (r *Reader) LegacyGrants() ([]Grant, error) {
	if r.policy == "" {
		return []Grant{}, nil
	}
	raw, err := os.ReadFile(r.policy)
	if err != nil || len(raw) > 1<<20 {
		return nil, ErrUnavailable
	}
	// Legacy files can still carry old switches. Import scope only; roles decide actions.
	var legacy []struct {
		Grant
		Logs           bool `json:"logs"`
		SecretMetadata bool `json:"secret_metadata"`
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&legacy) != nil || legacy == nil || d.Decode(new(any)) != io.EOF {
		return nil, ErrUnavailable
	}
	grants := make([]Grant, len(legacy))
	for i, g := range legacy {
		if g.Environment != nil || g.Revision != uuid.Nil {
			return nil, ErrUnavailable
		}
		grants[i] = g.Grant
	}
	if _, err := filterGrants(grants, uuid.Nil); err != nil {
		return nil, err
	}
	return grants, nil
}

func (r *Reader) grants(ctx context.Context, team uuid.UUID) (map[string]Grant, error) {
	var grants []Grant
	var err error
	if r.source != nil {
		grants, err = r.source.NamespaceGrants(ctx, team)
	} else {
		grants, err = r.LegacyGrants()
	}
	if err != nil {
		return nil, ErrUnavailable
	}
	return filterGrants(grants, team)
}

func filterGrants(grants []Grant, team uuid.UUID) (map[string]Grant, error) {
	seen := map[string]bool{}
	out := map[string]Grant{}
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
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	grants, err := r.grants(ctx, team)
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

type namespaceObject struct {
	Metadata struct {
		Name              string
		UID               uuid.UUID
		DeletionTimestamp *string
	}
	Status struct{ Phase string }
}

func (c *connection) verify(ctx context.Context, ns string, uid uuid.UUID) error {
	var namespace namespaceObject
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
	grants, err := r.grants(ctx, team)
	if err != nil {
		return nil, err
	}
	access, ok := grants[ns]
	if !ok {
		return nil, ErrDenied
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
	items, err := readPages(ctx, c, ns, kind, group, project)
	if err != nil {
		return nil, err
	}
	if err := c.verify(ctx, ns, access.UID); err != nil {
		return nil, err
	}
	if _, err := r.diagnosticGrant(ctx, team, ns, access.UID); err != nil {
		return nil, err
	}
	return items, nil
}

// Caller verifies the namespace and team grant around the whole read.
func readPages[T, V any](ctx context.Context, c *connection, ns, kind, group string, project func(T, string) (identity, V)) ([]V, error) {
	accept := "application/json"
	if kind == "configmaps" || kind == "secrets" {
		accept = metadataList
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
	return items, nil
}
