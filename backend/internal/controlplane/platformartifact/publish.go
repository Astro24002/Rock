package platformartifact

import (
	"context"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
	"os"
)

// PublishTar never extracts or executes the build output. The destination is
// supplied by the controller, not a tag embedded in the untrusted archive.
func (a Access) PublishTar(ctx context.Context, target, file string) (string, error) {
	info, err := os.Lstat(file)
	if err != nil || !info.Mode().IsRegular() || info.Size() > 2<<30 {
		return "", ErrReference
	}
	ref, err := a.image(target, true, "")
	if err != nil {
		return "", err
	}
	img, err := tarball.ImageFromPath(file, nil)
	if err != nil {
		return "", err
	}
	digest, err := img.Digest()
	if err != nil {
		return "", err
	}
	reader, err := a.puller(ctx, ref.Context())
	if err != nil {
		return "", err
	}
	old, err := targetDigest(ctx, reader, ref)
	if err != nil {
		return "", err
	}
	if old != "" {
		return "", ErrOverwrite
	}
	guard := registryTransport{origin: a.Endpoint, createOnly: manifestPath(ref), localBlobPrefix: "/v2/" + ref.Context().RepositoryStr() + "/blobs/"}
	tr, err := a.authenticateTransport(ctx, ref.Context().Registry, guard, ref.Context().Scope(transport.PushScope))
	if err != nil {
		return "", err
	}
	if err = remote.Write(ref, img, remote.WithContext(ctx), remote.WithTransport(tr), remote.WithJobs(2)); err != nil {
		return "", err
	}
	if err = a.VerifyImage(ctx, target, digest.String()); err != nil {
		return "", err
	}
	return digest.String(), nil
}

func (a Access) VerifyImage(ctx context.Context, target, digest string) error {
	ref, err := a.image(target, false, "")
	if err != nil {
		return err
	}
	reader, err := a.puller(ctx, ref.Context())
	if err != nil {
		return err
	}
	root, err := reader.Get(ctx, ref)
	if err != nil {
		return err
	}
	if root.Digest.String() != digest {
		return ErrDigest
	}
	return nil
}
