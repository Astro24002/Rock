package platformartifact

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/tarball"
	"github.com/google/go-containerregistry/pkg/v1/types"
	"github.com/stretchr/testify/require"
)

func TestPublishTarRedirectedBlobProbe(t *testing.T) {
	var probes, redirects, writes atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { redirects.Add(1) }))
	defer other.Close()
	reg := testRegistry(t, "publisher", func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == "HEAD" && strings.HasPrefix(r.URL.Path, "/v2/team/app/blobs/sha256:") {
			probes.Add(1)
			http.Redirect(w, r, other.URL+"/private", 307)
			return true
		}
		if r.Method == "HEAD" && r.URL.Path == "/v2/team/app/manifests/redirect" {
			http.Redirect(w, r, other.URL, 307)
			return true
		}
		if r.Method == "PUT" && strings.Contains(r.URL.Path, "/manifests/") {
			writes.Add(1)
			if r.Header.Get("If-None-Match") != "*" {
				t.Error("missing manifest guard")
			}
		}
		return false
	})
	image, err := random.Image(1024, 1)
	require.NoError(t, err)
	file := filepath.Join(t.TempDir(), "image.tar")
	require.NoError(t, tarball.WriteToFile(file, name.MustParseReference("example.org/local/image:test"), image))
	target := testRef(reg, "team/app:v1")
	_, err = reg.PublishTar(t.Context(), target, file)
	require.NoError(t, err)
	require.Positive(t, probes.Load())
	_, err = reg.PublishTar(t.Context(), target, file)
	require.ErrorIs(t, err, ErrOverwrite)
	_, err = reg.PublishTar(t.Context(), testRef(reg, "team/app:redirect"), file)
	require.ErrorIs(t, err, ErrRegistry)
	reason, method, status := RegistryRefusal(err)
	require.Equal(t, "redirect", reason)
	require.Equal(t, "HEAD", method)
	require.Equal(t, 307, status)
	require.Zero(t, redirects.Load())
	require.EqualValues(t, 1, writes.Load())
}

func tlsEndpoint(t *testing.T, h http.Handler) string {
	t.Helper()
	s := httptest.NewTLSServer(h)
	t.Cleanup(s.Close)
	// Trust only httptest's certificate, without disabling TLS verification.
	previous := http.DefaultTransport
	http.DefaultTransport = s.Client().Transport
	t.Cleanup(func() { http.DefaultTransport = previous })
	return s.URL
}

func testRegistry(t *testing.T, user string, intercept func(http.ResponseWriter, *http.Request) bool) Access {
	t.Helper()
	store := registry.New(registry.Logger(log.New(io.Discard, "", 0)))
	password := user + "-password"
	endpoint := tlsEndpoint(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		if !ok || u != user || p != password {
			w.Header().Set("WWW-Authenticate", `Basic realm="test"`)
			w.WriteHeader(401)
			return
		}
		if intercept != nil && intercept(w, r) {
			return
		}
		store.ServeHTTP(w, r)
	}))
	return Access{Endpoint: endpoint, Username: user, Password: []byte(password)}
}

func testRef(reg Access, suffix string) string {
	return strings.TrimPrefix(reg.Endpoint, "https://") + "/" + suffix
}

func seedImage(t *testing.T, reg Access, suffix string, image remote.Taggable) string {
	t.Helper()
	ref, err := reg.image(testRef(reg, suffix), true, "")
	require.NoError(t, err)
	tr, err := reg.authenticated(t.Context(), ref.Context().Registry, "")
	require.NoError(t, err)
	require.NoError(t, remote.Push(ref, image, remote.WithTransport(tr)))
	return ref.Name()
}

func TestCopyTLSIndexAndRetry(t *testing.T) {
	ctx := t.Context()
	src := testRegistry(t, "reader", nil)
	var writes atomic.Int32
	dst := testRegistry(t, "writer", func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != "GET" && r.Method != "HEAD" {
			writes.Add(1)
			if r.URL.Query().Has("from") {
				t.Error("unexpected cross-registry mount")
			}
		}
		return false
	})
	require.NoError(t, Check(ctx, src))
	bad := src
	bad.Password = []byte("wrong")
	require.Error(t, Check(ctx, bad))

	idx, err := random.Index(256, 2, 2)
	require.NoError(t, err)
	im, err := idx.IndexManifest()
	require.NoError(t, err)
	for i, arch := range []string{"amd64", "arm64"} {
		im.Manifests[i].Platform = &v1.Platform{OS: "linux", Architecture: arch}
	}
	hash, err := idx.Digest()
	require.NoError(t, err)
	source := seedImage(t, src, "team/nested/app:v1", idx)
	img, err := random.Image(123, 1)
	require.NoError(t, err)
	seedImage(t, src, "team2/app:hidden", img)
	catalog, err := List(ctx, src, "team", "")
	require.NoError(t, err)
	require.Equal(t, []string{"team/nested/app"}, catalog)
	tags, err := List(ctx, src, "team", "team/nested/app")
	require.NoError(t, err)
	require.Equal(t, []string{"v1"}, tags)
	for _, repo := range []string{"team2/app", "team/../other", "team//app", "team/app?x"} {
		_, err = List(ctx, src, "team", repo)
		require.ErrorIs(t, err, ErrTarget)
	}

	target := testRef(dst, "out/app:stable")
	stop := errors.New("checkpoint failed")
	_, err = Copy(ctx, src, dst, source, target, "", false, func(s, old string) error { return stop })
	require.ErrorIs(t, err, stop)
	require.Zero(t, writes.Load())
	var pin string
	result, err := Copy(ctx, src, dst, source, target, "", false, func(s, old string) error {
		require.Zero(t, writes.Load())
		require.Empty(t, old)
		require.Equal(t, hash.String(), s)
		pin = s
		seedImage(t, src, "team/nested/app:v1", img)
		return nil
	})
	require.NoError(t, err)
	require.Equal(t, pin, result.Digest)
	require.Positive(t, result.Size)
	to, err := dst.image(target, true, "")
	require.NoError(t, err)
	reader, err := dst.puller(ctx, to.Context())
	require.NoError(t, err)
	for _, child := range im.Manifests {
		d, err := reader.Get(ctx, to.Context().Digest(child.Digest.String()))
		require.NoError(t, err)
		got, err := d.Image()
		require.NoError(t, err)
		_, err = got.RawConfigFile()
		require.NoError(t, err)
		layers, err := got.Layers()
		require.NoError(t, err)
		for _, l := range layers {
			stream, err := l.Compressed()
			require.NoError(t, err)
			_, err = io.Copy(io.Discard, stream)
			require.NoError(t, err)
			require.NoError(t, stream.Close())
		}
	}
	before := writes.Load()
	var oldDigest string
	_, err = Copy(ctx, src, dst, source, target, "", false, func(s, old string) error {
		require.NotEqual(t, pin, s)
		oldDigest = old
		return nil
	})
	require.ErrorIs(t, err, ErrOverwrite)
	require.Equal(t, pin, oldDigest)
	require.Equal(t, before, writes.Load())
	newResult, err := Copy(ctx, src, dst, source, target, "", true, nil)
	require.NoError(t, err)
	require.NotEqual(t, pin, newResult.Digest)
	retry, err := Copy(ctx, src, dst, source, target, pin, true, nil)
	require.NoError(t, err)
	require.Equal(t, result, retry)
}

func TestStrictReferences(t *testing.T) {
	digest := "sha256:" + strings.Repeat("f", 64)
	for _, host := range []string{"docker.io", "Registry.example:443", "[::1]:5443", "localhost:5000"} {
		got, path, err := Parse(host+"/namespace/app@"+digest, false)
		require.NoError(t, err)
		require.Equal(t, host, got)
		require.Equal(t, "namespace/app", path)
		_, _, err = Parse(host+"/namespace/app@"+digest, true)
		require.ErrorIs(t, err, ErrReference)
	}
	for _, value := range []string{"app:v1", "team/app:v1", "r.test/team/app", "r.test/team/../app:v1",
		"r.test//app:v1", "r.test/team/app:v1@" + digest, "r.test/app@sha256:abcd", "r.test/app:v1\n"} {
		_, _, err := Parse(value, false)
		require.ErrorIs(t, err, ErrReference, value)
	}
	_, err := (Access{Endpoint: "https://index.docker.io"}).image("docker.io/namespace/app:v1", false, "")
	require.ErrorIs(t, err, ErrRegistry)
}

func TestPaginationCannotSwitchRepository(t *testing.T) {
	var escaped atomic.Int32
	reg := testRegistry(t, "reader", func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path == "/v2/" {
			return false
		}
		if r.URL.Path != "/v2/team/app/tags/list" {
			escaped.Add(1)
		}
		w.Header().Set("Link", `</v2/other/app/tags/list?n=10>; rel="next"`)
		io.WriteString(w, `{"tags":["visible"]}`)
		return true
	})
	_, err := List(t.Context(), reg, "team", "team/app")
	require.ErrorIs(t, err, ErrRegistry)
	require.Zero(t, escaped.Load())
}

func TestAnonymousHTTPRegistry(t *testing.T) {
	ctx := t.Context()
	server := httptest.NewServer(registry.New(registry.Logger(log.New(io.Discard, "", 0))))
	defer server.Close()
	reg := Access{Endpoint: server.URL}
	require.NoError(t, Check(ctx, reg))
	require.ErrorIs(t, Check(ctx, Access{Endpoint: server.URL, Username: "user", Password: []byte("pw")}), ErrRegistry)
	img, err := random.Image(256, 1)
	require.NoError(t, err)
	source := strings.TrimPrefix(server.URL, "http://") + "/src/app:v1"
	ref, err := reg.image(source, false, "")
	require.NoError(t, err)
	require.NoError(t, remote.Push(ref, img))
	_, err = Copy(ctx, reg, reg, source, strings.Replace(source, "/src/", "/dst/", 1), "", false, nil)
	require.NoError(t, err)
	repos, err := Catalog(ctx, reg, "")
	require.NoError(t, err)
	require.Equal(t, []string{"dst/app", "src/app"}, repos)
	tags, err := Catalog(ctx, reg, "dst/app")
	require.NoError(t, err)
	require.Equal(t, []string{"v1"}, tags)
	_, err = List(ctx, reg, "", "")
	require.ErrorIs(t, err, ErrTarget)
}

func TestTransportIsolation(t *testing.T) {
	var escaped atomic.Int32
	other := tlsEndpoint(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { escaped.Add(1) }))
	for _, challenge := range []bool{false, true} {
		endpoint := tlsEndpoint(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if challenge {
				w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer realm="%s/token"`, other))
				w.WriteHeader(401)
				return
			}
			http.Redirect(w, r, other, 307)
		}))
		err := Check(t.Context(), Access{endpoint, "admin", []byte("secret")})
		require.Error(t, err)
	}
	require.Zero(t, escaped.Load())
	require.Equal(t, "OCI_COPY_FAILED", SafeError(errors.New("secret")))
	for _, endpoint := range []string{"ftp://localhost:5000", "https://admin:secret@host.test", "https://host.test/path", "https://host.test:99999"} {
		require.ErrorIs(t, Check(t.Context(), Access{Endpoint: endpoint}), ErrRegistry)
	}
}

func TestCopyFailsClosed(t *testing.T) {
	ctx := t.Context()
	src := testRegistry(t, "reader", nil)
	img, err := random.Image(128, 1)
	require.NoError(t, err)
	source := seedImage(t, src, "team/app:v1", img)
	for _, status := range []int{401, 403, 500} {
		var writes atomic.Int32
		dst := testRegistry(t, "writer", func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method == "HEAD" {
				w.WriteHeader(status)
				return true
			}
			if r.Method != "GET" {
				writes.Add(1)
			}
			return false
		})
		_, err = Copy(ctx, src, dst, source, testRef(dst, "out/app:v1"), "", true, nil)
		require.Error(t, err)
		require.Zero(t, writes.Load())
	}
	var published atomic.Bool
	dst := testRegistry(t, "writer", func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path == "/v2/out/app/manifests/v1" {
			if r.Method == "PUT" {
				if r.Header.Get("If-None-Match") != "*" {
					t.Error("missing create-only condition")
				}
				published.Store(true)
			} else if published.Load() {
				w.Header().Set("Content-Type", string(types.OCIManifestSchema1))
				w.Header().Set("Content-Length", "100")
				w.Header().Set("Docker-Content-Digest", "sha256:"+strings.Repeat("0", 64))
				return true
			}
		}
		return false
	})
	_, err = Copy(ctx, src, dst, source, testRef(dst, "out/app:v1"), "", false, nil)
	require.ErrorIs(t, err, ErrDigest)
}

func TestCopyRejectsExternalLayer(t *testing.T) {
	var writes atomic.Int32
	dst := testRegistry(t, "writer", func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != "GET" && r.Method != "HEAD" {
			writes.Add(1)
		}
		return false
	})
	img, err := random.Image(128, 1)
	require.NoError(t, err)
	manifest, err := img.Manifest()
	require.NoError(t, err)
	manifest.Layers[0].URLs = []string{dst.Endpoint + "/external"}
	src := testRegistry(t, "reader", func(w http.ResponseWriter, r *http.Request) bool {
		if strings.Contains(r.URL.Path, "/manifests/") {
			w.Header().Set("Content-Type", string(types.DockerManifestSchema2))
			json.NewEncoder(w).Encode(manifest)
			return true
		}
		return false
	})
	_, err = Copy(t.Context(), src, dst, testRef(src, "team/app:v1"), testRef(dst, "out/app:v1"), "", false, nil)
	require.ErrorIs(t, err, ErrReference)
	require.Zero(t, writes.Load())
}
