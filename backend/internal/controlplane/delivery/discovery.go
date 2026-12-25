package delivery

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/distribution/reference"
	"github.com/google/uuid"
	"rock/internal/controlplane/credential"
)

type DiscoveryActor struct {
	TeamID, UserID, MembershipID uuid.UUID
}

type DiscoverySource struct {
	TargetID      uuid.UUID `json:"target_id"`
	TargetVersion int       `json:"target_version"`
	ReadOnly      bool      `json:"read_only"`
	ClusterUID    uuid.UUID `json:"cluster_uid" gorm:"uniqueIndex:uk_discovery_name;uniqueIndex:uk_discovery_uid"`
	Namespace     string    `json:"namespace" gorm:"uniqueIndex:uk_discovery_name"`
	NamespaceUID  uuid.UUID `json:"namespace_uid"`
}

type DiscoveredDeployment struct {
	Name         string    `json:"name" gorm:"uniqueIndex:uk_discovery_name"`
	UID          uuid.UUID `json:"uid" gorm:"uniqueIndex:uk_discovery_uid"`
	Manager      string    `json:"manager"`
	Images       []string  `json:"images" gorm:"serializer:json"`
	ConfigDigest string    `json:"config_digest"`
	PreviewHash  string    `json:"preview_hash,omitempty" gorm:"-"`
}

type DiscoveryPreview struct {
	DiscoverySource
	Truncated   bool                   `json:"truncated"`
	Deployments []DiscoveredDeployment `json:"deployments"`
}

type DiscoveryImport struct {
	ID                   uuid.UUID `json:"id" gorm:"primaryKey"`
	TeamID               uuid.UUID `json:"-" gorm:"index"`
	ApplicationID        uuid.UUID `json:"application_id"`
	DiscoverySource      `gorm:"embedded"`
	DiscoveredDeployment `gorm:"embedded"`
	CreatedBy            uuid.UUID `json:"created_by"`
	CreatedAt            time.Time `json:"created_at"`
	Handover             *Handover `json:"handover,omitempty" gorm:"-"`
}

func (DiscoveryImport) TableName() string { return "discovery_imports" }

type DiscoveryRequest struct {
	ApplicationID uuid.UUID `json:"application_id"`
	TargetID      uuid.UUID `json:"target_id"`
	TargetVersion int       `json:"target_version"`
	ReadOnly      bool      `json:"read_only"`
	Name          string    `json:"name"`
	UID           uuid.UUID `json:"uid"`
	PreviewHash   string    `json:"preview_hash"`
}

var deploymentDNS = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$`)
var discoveryHash = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

func (r DiscoveryRequest) Valid() bool {
	return r.ReadOnly && r.ApplicationID != uuid.Nil && r.TargetID != uuid.Nil && r.TargetVersion > 0 &&
		r.UID != uuid.Nil && len(r.Name) <= 253 && deploymentDNS.MatchString(r.Name) && discoveryHash.MatchString(r.PreviewHash)
}

type discoveryObject struct {
	Kind, APIVersion string
	Metadata         struct {
		Name, Namespace     string
		UID                 uuid.UUID
		DeletionTimestamp   *string
		Labels, Annotations map[string]string
		OwnerReferences     json.RawMessage
	}
	Spec json.RawMessage
}

func (o discoveryObject) manager() string {
	l, a := o.Metadata.Labels, o.Metadata.Annotations
	managed := strings.ToLower(l["app.kubernetes.io/managed-by"])
	switch {
	case l["argocd.argoproj.io/instance"] != "" || a["argocd.argoproj.io/tracking-id"] != "" || managed == "argocd":
		return "argocd"
	case l["kustomize.toolkit.fluxcd.io/name"] != "" || l["helm.toolkit.fluxcd.io/name"] != "" || managed == "flux":
		return "flux"
	case managed == "helm" || a["meta.helm.sh/release-name"] != "":
		return "helm"
	case l["rock.dev/binding-id"] != "" || managed == "rock":
		return "rock"
	case managed == "manual":
		return "manual"
	default:
		return "unknown"
	}
}

func (o discoveryObject) images() ([]string, error) {
	type container struct{ Image string }
	var spec struct {
		Template struct {
			Spec struct{ InitContainers, Containers []container }
		}
	}
	if json.Unmarshal(o.Spec, &spec) != nil || len(spec.Template.Spec.Containers) == 0 {
		return nil, credential.ErrClusterUnavailable
	}
	pod := spec.Template.Spec
	if len(pod.InitContainers)+len(pod.Containers) > 32 {
		return nil, credential.ErrClusterUnavailable
	}
	var images []string
	for _, c := range append(pod.InitContainers, pod.Containers...) {
		image := "unknown"
		if len(c.Image) <= 512 {
			if _, err := reference.Parse(c.Image); err == nil {
				image = c.Image
			}
		}
		images = append(images, image)
	}
	return images, nil
}

type TargetConnection func(context.Context, credential.DeploymentTarget) (credential.KubeConfig, []byte, error)

// Discover reads exactly one bounded page. No continuation, raw spec or arbitrary metadata leaves this boundary.
func Discover(ctx context.Context, vault *credential.Vault, connect TargetConnection, target credential.DeploymentTarget, actor DiscoveryActor, membershipVersion int) (DiscoveryPreview, error) {
	return discover(ctx, vault, connect, target, actor, membershipVersion, nil)
}

func discover(ctx context.Context, vault *credential.Vault, connect TargetConnection, target credential.DeploymentTarget, actor DiscoveryActor, membershipVersion int, inspect func(discoveryObject, DiscoveredDeployment) error) (DiscoveryPreview, error) {
	var empty DiscoveryPreview
	id, err := uuid.Parse(target.ID)
	if err != nil || id == uuid.Nil || target.TeamID != actor.TeamID.String() || target.Kind != "kubernetes" || target.Version < 1 || strings.HasPrefix(target.Namespace, "kube-") {
		return empty, ErrInvalid
	}
	cfg, token, err := connect(ctx, target)
	if err != nil {
		return empty, err
	}
	defer clear(token)
	endpoint, err := url.Parse(cfg.Endpoint)
	if err != nil || endpoint.EscapedPath() != "" && endpoint.EscapedPath() != "/" {
		return empty, ErrInvalid
	}
	client, err := cfg.Client()
	if err != nil {
		return empty, err
	}
	defer client.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	source := DiscoverySource{TargetID: id, TargetVersion: cfg.Version, Namespace: cfg.Namespace, ReadOnly: true}
	source.ClusterUID, err = credential.NamespaceUID(ctx, cfg, token, "kube-system")
	if err != nil {
		return empty, err
	}
	source.NamespaceUID, err = credential.NamespaceUID(ctx, cfg, token, cfg.Namespace)
	if err != nil || source.NamespaceUID == source.ClusterUID {
		return empty, credential.ErrClusterUnavailable
	}
	path := strings.TrimRight(cfg.Endpoint, "/") + "/apis/apps/v1/namespaces/" + cfg.Namespace + "/deployments?limit=50"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, path, nil)
	if err != nil {
		return empty, credential.ErrClusterUnavailable
	}
	req.Header.Set("Authorization", "Bearer "+string(token))
	resp, err := client.Do(req)
	if err != nil {
		return empty, credential.ErrClusterUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return empty, credential.ErrClusterUnavailable
	}
	const limit = 4 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	defer clear(raw)
	var list struct {
		Kind, APIVersion string
		Metadata         struct{ Continue string }
		Items            []json.RawMessage
	}
	if err != nil || len(raw) > limit || json.Unmarshal(raw, &list) != nil || list.Kind != "DeploymentList" || list.APIVersion != "apps/v1" || list.Items == nil || len(list.Items) > 50 {
		return empty, credential.ErrClusterUnavailable
	}
	p := DiscoveryPreview{DiscoverySource: source, Truncated: list.Metadata.Continue != "", Deployments: []DiscoveredDeployment{}}
	names, uids := map[string]bool{}, map[uuid.UUID]bool{}
	for _, item := range list.Items {
		var obj discoveryObject
		if json.Unmarshal(item, &obj) != nil || obj.Kind != "" && obj.Kind != "Deployment" || obj.APIVersion != "" && obj.APIVersion != "apps/v1" {
			return empty, credential.ErrClusterUnavailable
		}
		m := obj.Metadata
		if m.Namespace != cfg.Namespace || len(m.Name) > 253 || !deploymentDNS.MatchString(m.Name) || m.UID == uuid.Nil || names[m.Name] || uids[m.UID] {
			return empty, credential.ErrClusterUnavailable
		}
		names[m.Name], uids[m.UID] = true, true
		owner, labeled := m.Labels["rock.dev/team-id"]
		if m.DeletionTimestamp != nil || labeled && owner != target.TeamID {
			continue
		}
		images, err := obj.images()
		if err != nil {
			return empty, err
		}
		d := DiscoveredDeployment{Name: m.Name, UID: m.UID, Manager: obj.manager(), Images: images}
		d.ConfigDigest = vault.DiscoveryDigest(target.TeamID+":"+m.UID.String(), []byte(Hash(obj.Spec)))
		if inspect != nil {
			if err := inspect(obj, d); err != nil {
				return empty, err
			}
		}
		// Bind the reviewed object and ownership hints, excluding status and resourceVersion churn.
		d.PreviewHash = vault.DiscoveryDigest("preview", []byte(Hash([]any{actor, membershipVersion, source, d, m})))
		p.Deployments = append(p.Deployments, d)
	}
	return p, nil
}
