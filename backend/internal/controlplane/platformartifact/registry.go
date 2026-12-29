package platformartifact

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/distribution/reference"
	"github.com/docker/distribution/registry/client/auth/challenge"
	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
)

var (
	domainPattern = regexp.MustCompile("^" + reference.DomainRegexp.String() + "$")
	ErrReference  = errors.New("invalid OCI image reference")
	ErrRegistry   = errors.New("image registry is not registered")
	ErrTarget     = errors.New("target namespace is not authorized")
	ErrOverwrite  = errors.New("target tag already exists")
	ErrDigest     = errors.New("registry digest mismatch")
)

type Access struct {
	Endpoint, Username string
	Password           []byte
}

type Registry struct {
	Key, Name, Endpoint, Username string
	Version                       int
}

func validHost(host string) bool {
	if host == "" || len(host) > 261 || !domainPattern.MatchString(host) {
		return false
	}
	u, err := url.Parse("https://" + host)
	if err != nil || u.Host != host || (host[0] == '[' && net.ParseIP(u.Hostname()) == nil) {
		return false
	}
	if port := u.Port(); port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		return err == nil && n != 0
	}
	return host == "localhost" || strings.ContainsAny(host, ".:")
}

func validDigest(value string) bool {
	h, err := v1.NewHash(value)
	return err == nil && h.Algorithm == "sha256"
}

// Parse deliberately avoids Docker Hub normalization and implicit latest tags.
func Parse(value string, target bool) (host, repository string, err error) {
	if len(value) > 512 {
		return "", "", ErrReference
	}
	ref, err := reference.Parse(value)
	named, ok := ref.(reference.Named)
	if err != nil || !ok {
		return "", "", ErrReference
	}
	host, repository = reference.Domain(named), reference.Path(named)
	_, tagged := ref.(reference.Tagged)
	digest, digested := ref.(reference.Digested)
	if !validHost(host) || tagged == digested || (digested && (target || !validDigest(digest.Digest().String()))) {
		return "", "", ErrReference
	}
	return host, repository, nil
}

func within(repo, namespace string) bool {
	return namespace != "" && strings.HasPrefix(repo, namespace+"/")
}

func ValidateSource(value string, registries []Registry) (string, error) {
	host, _, err := Parse(value, false)
	if err != nil {
		return "", err
	}
	for _, reg := range registries {
		if reg.Endpoint == "https://"+host || reg.Endpoint == "http://"+host {
			return reg.Key, nil
		}
	}
	return "", ErrRegistry
}

func ValidateTarget(value, endpoint, namespace string) error {
	host, repo, err := Parse(value, true)
	if err != nil {
		return err
	}
	if endpoint != "https://"+host && endpoint != "http://"+host {
		return ErrRegistry
	}
	if !within(repo, namespace) {
		return ErrTarget
	}
	return nil
}

func (a Access) Validate() error {
	_, err := a.registry()
	return err
}

func (a Access) registry() (name.Registry, error) {
	scheme, host, ok := strings.Cut(a.Endpoint, "://")
	if !ok || !validHost(host) {
		return name.Registry{}, ErrRegistry
	}
	opts := []name.Option{name.StrictValidation}
	switch scheme {
	case "https":
	case "http":
		if a.Username != "" || len(a.Password) != 0 {
			return name.Registry{}, ErrRegistry
		}
		opts = append(opts, name.Insecure)
	default:
		return name.Registry{}, ErrRegistry
	}
	reg, err := name.NewRegistry(host, opts...)
	if err != nil || reg.RegistryStr() != host {
		return name.Registry{}, ErrRegistry
	}
	return reg, nil
}

// This guard sits below authentication, so it also covers token exchanges,
// localhost HTTP fallback, pagination and registry-supplied upload URLs.
type registryTransport struct {
	origin          string
	createOnly      string
	localBlobPrefix string
}

// Do not put registry-supplied URLs, upload state or headers in diagnostics.
type registryRefusal struct {
	reason, method string
	status         int
}

func (r *registryRefusal) Error() string { return r.reason }
func (r *registryRefusal) Unwrap() error { return ErrRegistry }

func RegistryRefusal(err error) (reason, method string, status int) {
	var refusal *registryRefusal
	if errors.As(err, &refusal) {
		return refusal.reason, refusal.method, refusal.status
	}
	return "", "", 0
}

func (t registryTransport) allowed(u *url.URL) bool {
	return u.Scheme+"://"+u.Host == t.origin && u.User == nil && u.Opaque == ""
}

func (t registryTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if !t.allowed(req.URL) || (req.Host != "" && req.Host != req.URL.Host) {
		if req.Body != nil {
			req.Body.Close()
		}
		return nil, &registryRefusal{"request_origin", req.Method, 0}
	}
	if req.Method == http.MethodPut && req.URL.Path == t.createOnly {
		req = req.Clone(req.Context())
		req.Header.Set("If-None-Match", "*")
	}
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		resp.Body.Close()
		// A registry backed by object storage may redirect blob HEADs. For a
		// local CI tar only, decline deduplication and upload to the original
		// registry instead. Never change manifest checks or follow Location.
		if req.Method == http.MethodHead && resp.StatusCode == http.StatusTemporaryRedirect && t.localBlobPrefix != "" {
			if digest, ok := strings.CutPrefix(req.URL.EscapedPath(), t.localBlobPrefix); ok && validDigest(digest) {
				return &http.Response{Request: req, StatusCode: http.StatusNotFound, Status: "404 Not Found", Header: make(http.Header), Body: http.NoBody}, nil
			}
		}
		return nil, &registryRefusal{"redirect", req.Method, resp.StatusCode}
	}
	// Check the advertised realm before the library normalizes its scheme.
	if resp.StatusCode == http.StatusUnauthorized {
		for _, c := range challenge.ResponseChallenges(resp) {
			if strings.EqualFold(c.Scheme, "bearer") {
				realm, err := url.Parse(c.Parameters["realm"])
				if err != nil || !t.allowed(realm) {
					resp.Body.Close()
					return nil, &registryRefusal{"token_realm", req.Method, resp.StatusCode}
				}
			}
		}
	}
	if loc := resp.Header.Get("Location"); loc != "" {
		u, err := req.URL.Parse(loc)
		if err != nil || !t.allowed(u) {
			resp.Body.Close()
			return nil, &registryRefusal{"location_origin", req.Method, resp.StatusCode}
		}
	}
	return resp, nil
}

func (a Access) authenticated(ctx context.Context, reg name.Registry, createOnly string, scopes ...string) (http.RoundTripper, error) {
	return a.authenticateTransport(ctx, reg, registryTransport{origin: a.Endpoint, createOnly: createOnly}, scopes...)
}

func (a Access) authenticateTransport(ctx context.Context, reg name.Registry, tr registryTransport, scopes ...string) (http.RoundTripper, error) {
	auth := authn.Anonymous
	if a.Username != "" {
		auth = &authn.Basic{Username: a.Username, Password: string(a.Password)}
	}
	return transport.NewWithContext(ctx, reg, auth, tr, scopes)
}

func Check(ctx context.Context, reg Access) error {
	r, err := reg.registry()
	if err != nil {
		return err
	}
	tr, err := reg.authenticated(ctx, r, "")
	if err != nil {
		return err
	}
	// A challenge alone does not prove the supplied credentials work.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reg.Endpoint+"/v2/", nil)
	if err != nil {
		return err
	}
	resp, err := tr.RoundTrip(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return transport.CheckError(resp, http.StatusOK)
}

func ValidPath(path string) bool {
	_, repo, err := Parse("example.org/"+path+":tag", false)
	return err == nil && repo == path
}

func List(ctx context.Context, reg Access, namespace, repo string) ([]string, error) {
	if !ValidPath(namespace) || repo != "" && !within(repo, namespace) {
		return nil, ErrTarget
	}
	return list(ctx, reg, namespace, repo)
}

// Catalog is restricted to platform administrators. Team reads always use List.
func Catalog(ctx context.Context, reg Access, repo string) ([]string, error) {
	return list(ctx, reg, "", repo)
}

func list(ctx context.Context, reg Access, namespace, repo string) ([]string, error) {
	r, err := reg.registry()
	if err != nil {
		return nil, err
	}
	if repo != "" && (!ValidPath(repo) || r.Repo(repo).RepositoryStr() != repo) {
		return nil, ErrTarget
	}
	scope := r.Scope(transport.PullScope)
	if repo != "" {
		scope = r.Repo(repo).Scope(transport.PullScope)
	}
	tr, err := reg.authenticated(ctx, r, "", scope)
	if err != nil {
		return nil, err
	}
	puller, err := remote.NewPuller(remote.WithTransport(tr))
	if err != nil {
		return nil, err
	}
	// A next-page URL may change the cursor, never the repository or origin.
	path := "/v2/_catalog"
	var nextPage func() ([]string, string, error)
	if repo == "" {
		pages, err := puller.Catalogger(ctx, r)
		if err != nil {
			return nil, err
		}
		nextPage = func() ([]string, string, error) {
			page, err := pages.Next(ctx)
			if err != nil {
				return nil, "", err
			}
			return page.Repos, page.Next, nil
		}
	} else {
		path = "/v2/" + repo + "/tags/list"
		pages, err := puller.Lister(ctx, r.Repo(repo))
		if err != nil {
			return nil, err
		}
		nextPage = func() ([]string, string, error) {
			page, err := pages.Next(ctx)
			if err != nil {
				return nil, "", err
			}
			return page.Tags, page.Next, nil
		}
	}
	out := []string{}
	seen := map[string]bool{}
	for {
		items, next, err := nextPage()
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			if repo == "" {
				if namespace != "" && !within(item, namespace) || !ValidPath(item) {
					continue
				}
			} else if item == "" || reference.TagRegexp.FindString(item) != item {
				continue
			}
			out = append(out, item)
		}
		if next == "" {
			break
		}
		u, err := url.Parse(next)
		if err != nil || u.Scheme+"://"+u.Host != reg.Endpoint || u.User != nil || u.EscapedPath() != path || seen[next] {
			return nil, ErrRegistry
		}
		seen[next] = true
	}
	sort.Strings(out)
	return out, nil
}

func SafeError(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrOverwrite):
		return "TARGET_EXISTS"
	case errors.Is(err, ErrRegistry):
		return "REGISTRY_NOT_ALLOWED"
	case errors.Is(err, ErrTarget):
		return "TARGET_NOT_AUTHORIZED"
	case errors.Is(err, ErrReference):
		return "INVALID_IMAGE_REFERENCE"
	case errors.Is(err, ErrDigest):
		return "DIGEST_MISMATCH"
	case errors.Is(err, context.Canceled):
		return "CANCELED"
	case errors.Is(err, context.DeadlineExceeded):
		return "OCI_TIMEOUT"
	default:
		return "OCI_COPY_FAILED"
	}
}
