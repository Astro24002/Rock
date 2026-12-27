package platformartifact

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strings"

	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
)

type CopyResult struct {
	Digest string
	Size   int64
}

func (a Access) image(value string, target bool, pinned string) (name.Reference, error) {
	host, path, err := Parse(value, target)
	if err != nil {
		return nil, err
	}
	reg, err := a.registry()
	if err != nil || reg.RegistryStr() != host || reg.Repo(path).RepositoryStr() != path {
		return nil, ErrRegistry
	}
	repo := reg.Repo(path)
	if _, digest, ok := strings.Cut(value, "@"); ok {
		if pinned != "" && pinned != digest {
			return nil, ErrDigest
		}
		return repo.Digest(digest), nil
	}
	if pinned != "" {
		if !validDigest(pinned) {
			return nil, ErrReference
		}
		return repo.Digest(pinned), nil
	}
	return repo.Tag(value[strings.LastIndexByte(value, ':')+1:]), nil
}

func (a Access) puller(ctx context.Context, repo name.Repository) (*remote.Puller, error) {
	tr, err := a.authenticated(ctx, repo.Registry, "", repo.Scope(transport.PullScope))
	if err != nil {
		return nil, err
	}
	return remote.NewPuller(remote.WithTransport(tr))
}

func manifestPath(ref name.Reference) string {
	return "/v2/" + ref.Context().RepositoryStr() + "/manifests/" + ref.Identifier()
}

func targetDigest(ctx context.Context, pull *remote.Puller, ref name.Reference) (string, error) {
	desc, err := pull.Head(ctx, ref)
	if err == nil {
		return desc.Digest.String(), nil
	}
	// A token refresh or registry ping can also return 404.
	var failure *transport.Error
	if errors.As(err, &failure) && failure.StatusCode == http.StatusNotFound &&
		failure.Request != nil && failure.Request.Method == http.MethodHead && failure.Request.URL.Path == manifestPath(ref) {
		return "", nil
	}
	return "", err
}

// Copy pins the root once. Retries read the checkpoint digest directly, even
// if the original source tag has moved or disappeared.
func Copy(ctx context.Context, src, dst Access, source, target, pinned string, overwrite bool, checkpoint func(sourceDigest, oldDigest string) error) (CopyResult, error) {
	from, err := src.image(source, false, pinned)
	if err != nil {
		return CopyResult{}, err
	}
	to, err := dst.image(target, true, "")
	if err != nil {
		return CopyResult{}, err
	}
	reader, err := src.puller(ctx, from.Context())
	if err != nil {
		return CopyResult{}, err
	}
	root, err := reader.Get(ctx, from)
	if err != nil {
		return CopyResult{}, err
	}
	if ManifestKind(bytes.NewReader(root.Manifest)) != "image" {
		return CopyResult{}, ErrReference
	}
	digest := root.Digest.String()
	// A target outage must not let a later retry silently follow a moved tag.
	if checkpoint != nil {
		if err := checkpoint(digest, ""); err != nil {
			return CopyResult{}, err
		}
	}
	observer, err := dst.puller(ctx, to.Context())
	if err != nil {
		return CopyResult{}, err
	}
	old, err := targetDigest(ctx, observer, to)
	if err != nil {
		return CopyResult{}, err
	}
	if checkpoint != nil && old != "" {
		if err := checkpoint(digest, old); err != nil {
			return CopyResult{}, err
		}
	}
	if old != "" && !overwrite {
		return CopyResult{}, ErrOverwrite
	}
	if old != "" {
		previous, err := observer.Get(ctx, to.Context().Digest(old))
		if err != nil {
			return CopyResult{}, err
		}
		if ManifestKind(bytes.NewReader(previous.Manifest)) != "image" {
			return CopyResult{}, ErrOverwrite
		}
	}

	plan := copyPlan{reader: reader, repo: from.Context(), seen: make(map[v1.Hash]bool)}
	if err := plan.collect(ctx, root, 0); err != nil {
		return CopyResult{}, err
	}
	var createOnly string
	if !overwrite {
		createOnly = manifestPath(to)
	}
	tr, err := dst.authenticated(ctx, to.Context().Registry, createOnly, to.Scope(transport.PushScope))
	if err != nil {
		return CopyResult{}, err
	}
	push, err := remote.NewPusher(remote.WithTransport(tr))
	if err != nil {
		return CopyResult{}, err
	}
	if err := plan.upload(ctx, push, to.Context()); err != nil {
		return CopyResult{}, err
	}
	// Registries may ignore If-None-Match. Recheck immediately before publishing.
	current, err := targetDigest(ctx, observer, to)
	if err != nil {
		return CopyResult{}, err
	}
	if current != old {
		return CopyResult{}, ErrOverwrite
	}
	if err := push.Put(ctx, to, root); err != nil {
		var failure *transport.Error
		if errors.As(err, &failure) && failure.StatusCode == http.StatusPreconditionFailed {
			return CopyResult{}, ErrOverwrite
		}
		return CopyResult{}, err
	}
	written, err := observer.Head(ctx, to)
	if err != nil {
		return CopyResult{}, err
	}
	if written.Digest != root.Digest {
		return CopyResult{}, ErrDigest
	}
	return CopyResult{Digest: digest, Size: plan.size}, nil
}

// Keep raw manifests in dependency order. Resolving an index as an Image
// would silently select just the local platform.
type copyPlan struct {
	reader    *remote.Puller
	repo      name.Repository
	seen      map[v1.Hash]bool
	manifests []*remote.Descriptor
	blobs     []v1.Descriptor
	size      int64
}

func (p *copyPlan) collect(ctx context.Context, d *remote.Descriptor, depth int) error {
	if depth > 16 || len(p.seen) > 10000 {
		return ErrReference
	}
	p.seen[d.Digest] = true
	switch {
	case d.MediaType.IsIndex():
		var index v1.IndexManifest
		if json.Unmarshal(d.Manifest, &index) != nil || index.SchemaVersion != 2 || index.Subject != nil || len(index.Manifests) == 0 {
			return ErrReference
		}
		for _, child := range index.Manifests {
			if len(child.URLs) != 0 || !validDigest(child.Digest.String()) {
				return ErrReference
			}
			if p.seen[child.Digest] {
				continue
			}
			nested, err := p.reader.Get(ctx, p.repo.Digest(child.Digest.String()))
			if err != nil {
				return err
			}
			if nested.Size != child.Size || nested.MediaType != child.MediaType {
				return ErrDigest
			}
			if err := p.collect(ctx, nested, depth+1); err != nil {
				return err
			}
		}
	case d.MediaType.IsImage():
		var image v1.Manifest
		if json.Unmarshal(d.Manifest, &image) != nil || image.SchemaVersion != 2 || image.Subject != nil {
			return ErrReference
		}
		for _, blob := range append(image.Layers, image.Config) {
			if len(blob.URLs) != 0 || !blob.MediaType.IsDistributable() || !validDigest(blob.Digest.String()) ||
				blob.Size < 0 || blob.Size > math.MaxInt64-p.size {
				return ErrReference
			}
			if !p.seen[blob.Digest] {
				p.seen[blob.Digest] = true
				p.blobs = append(p.blobs, blob)
				p.size += blob.Size
			}
		}
	default:
		return ErrReference
	}
	if depth != 0 {
		p.manifests = append(p.manifests, d)
	}
	return nil
}

// Hide MountableLayer so the destination never receives the source registry
// or repository in cross-repository mount parameters.
type registryBlob struct {
	v1.Layer
	size int64
}

func (b registryBlob) Size() (int64, error) { return b.size, nil }

func (p *copyPlan) upload(ctx context.Context, push *remote.Pusher, repo name.Repository) error {
	for _, blob := range p.blobs {
		layer, err := p.reader.Layer(ctx, p.repo.Digest(blob.Digest.String()))
		if err != nil {
			return err
		}
		if err := push.Upload(ctx, repo, registryBlob{layer, blob.Size}); err != nil {
			return err
		}
	}
	for _, child := range p.manifests {
		if err := push.Put(ctx, repo.Digest(child.Digest.String()), child); err != nil {
			return err
		}
	}
	return nil
}
