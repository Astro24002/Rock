package artifact

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/distribution/reference"
	"github.com/google/uuid"
	"github.com/opencontainers/go-digest"
	"rock/internal/controlplane/projectci"
	"rock/internal/controlplane/task"
)

const (
	ociManifest    = "application/vnd.oci.image.manifest.v1+json"
	ociIndex       = "application/vnd.oci.image.index.v1+json"
	dockerManifest = "application/vnd.docker.distribution.manifest.v2+json"
	dockerIndex    = "application/vnd.docker.distribution.manifest.list.v2+json"
	maxManifest    = 4 << 20
)

type Claim struct {
	MessageID, Token, TeamID, OriginID                       uuid.UUID
	RegistryKey, RegistryHost, Namespace, Repository, Digest string
	RegistryVersion, Attempt                                 int
}

type Outcome struct {
	Availability, Reason string
	Retry                bool
}

type Store interface {
	ClaimArtifact(context.Context, time.Time) (Claim, error)
	TeamRegistryAccess(context.Context, uuid.UUID, string) (projectci.TeamRegistry, []byte, error)
	FinishArtifact(context.Context, Claim, Outcome, time.Time) error
}

type Controller struct {
	Store     Store
	Transport http.RoundTripper
}

func (c *Controller) Run(ctx context.Context, report task.Report) {
	task.Poll(ctx, 3*time.Second, 20, c.Once, report)
}

func (c *Controller) Once(ctx context.Context) error {
	claim, err := c.Store.ClaimArtifact(ctx, time.Now().UTC())
	if err != nil {
		return err
	}
	work, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	outcome := c.Check(work, claim)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return c.Store.FinishArtifact(ctx, claim, outcome, time.Now().UTC())
}

// Check revalidates a pinned manifest without changing the original CI evidence.
func (c *Controller) Check(ctx context.Context, claim Claim) Outcome {
	if strings.HasPrefix(claim.RegistryKey, "platform:") {
		if store, ok := c.Store.(interface {
			CheckPlatformArtifact(context.Context, Claim) Outcome
		}); ok {
			return store.CheckPlatformArtifact(ctx, claim)
		}
		return Outcome{"rejected", "REGISTRY_CHANGED", false}
	}
	cfg, pass, err := c.Store.TeamRegistryAccess(ctx, claim.TeamID, claim.RegistryKey)
	defer clear(pass)
	if err != nil {
		return Outcome{"unavailable", "REGISTRY_ACCESS_FAILED", true}
	}
	return c.check(ctx, claim, cfg, pass)
}

func (c *Controller) check(ctx context.Context, claim Claim, cfg projectci.TeamRegistry, pass []byte) Outcome {
	// Never send credentials to a host selected by Workflow output or a redirect.
	if !cfg.IsImage() || cfg.TeamID != claim.TeamID.String() || cfg.RegistryKey != claim.RegistryKey || cfg.Version != claim.RegistryVersion || cfg.Endpoint != "https://"+claim.RegistryHost || claim.Namespace == "" || !strings.HasPrefix(claim.Repository, claim.Namespace+"/") {
		return Outcome{"rejected", "REGISTRY_CHANGED", false}
	}
	image, err := reference.Parse(claim.RegistryHost + "/" + claim.Repository + "@" + claim.Digest)
	canonical, ok := image.(reference.Canonical)
	if err != nil || !ok || canonical.Digest().Algorithm() != "sha256" || reference.Path(canonical) != claim.Repository {
		return Outcome{"rejected", "INVALID_REFERENCE", false}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cfg.Endpoint+"/v2/"+claim.Repository+"/manifests/"+claim.Digest, nil)
	if err != nil {
		return Outcome{"rejected", "INVALID_REFERENCE", false}
	}
	req.Header.Set("Accept", ociManifest+", "+ociIndex+", "+dockerManifest+", "+dockerIndex)
	if cfg.Username != "" {
		req.SetBasicAuth(cfg.Username, string(pass))
	}
	client := http.Client{Transport: c.Transport, Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return Outcome{"unavailable", "REGISTRY_UNREACHABLE", true}
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return Outcome{"unavailable", "MANIFEST_MISSING", false}
	case http.StatusUnauthorized, http.StatusForbidden:
		return Outcome{"rejected", "REGISTRY_DENIED", false}
	default:
		return Outcome{"unavailable", "REGISTRY_ERROR", resp.StatusCode >= 500 || resp.StatusCode == 429 || resp.StatusCode == 408}
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxManifest+1))
	if err != nil {
		return Outcome{"unavailable", "REGISTRY_UNREACHABLE", true}
	}
	if len(data) > maxManifest {
		return Outcome{"rejected", "MANIFEST_TOO_LARGE", false}
	}
	header := resp.Header.Get("Docker-Content-Digest")
	if fmt.Sprintf("sha256:%x", sha256.Sum256(data)) != claim.Digest || (header != "" && header != claim.Digest) {
		return Outcome{"rejected", "DIGEST_MISMATCH", false}
	}
	media, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil || !imageManifest(media, data) {
		return Outcome{"rejected", "INVALID_MANIFEST", false}
	}
	return Outcome{Availability: "available"}
}

type descriptor struct {
	MediaType string
	Digest    digest.Digest
	Size      *int64
	Platform  struct{ OS, Architecture string }
}

func (d descriptor) valid() bool {
	return d.MediaType != "" && d.Size != nil && *d.Size >= 0 && d.Digest.Validate() == nil
}

func imageManifest(media string, data []byte) bool {
	var doc struct {
		SchemaVersion           int
		MediaType, ArtifactType string
		Config                  descriptor
		Layers, Manifests       []descriptor
	}
	if json.Unmarshal(data, &doc) != nil || doc.SchemaVersion != 2 || doc.ArtifactType != "" || doc.MediaType != "" && doc.MediaType != media {
		return false
	}
	switch media {
	case ociManifest, dockerManifest:
		if !doc.Config.valid() || doc.Layers == nil {
			return false
		}
		for _, layer := range doc.Layers {
			if !layer.valid() {
				return false
			}
		}
		return media == ociManifest && doc.Config.MediaType == "application/vnd.oci.image.config.v1+json" || media == dockerManifest && doc.Config.MediaType == "application/vnd.docker.container.image.v1+json"
	case ociIndex, dockerIndex:
		found := false
		for _, child := range doc.Manifests {
			if !child.valid() {
				return false
			}
			p := child.Platform
			if (child.MediaType == ociManifest || child.MediaType == dockerManifest) && p.OS != "" && p.OS != "unknown" && p.Architecture != "" && p.Architecture != "unknown" {
				found = true
			}
		}
		return found
	}
	return false
}
